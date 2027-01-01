package ghapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/logparser"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/pricing"
	"github.com/trimci/trimci/internal/ratelimit"
)

// CreatedPR summarizes a newly opened silent Draft optimization PR on GitHub.
type CreatedPR struct {
	Number     int
	NodeID     string
	HeadSHA    string
	BranchName string
	HTMLURL    string
}

// GitHubGateway defines the outbound Hexagonal port for all GitHub REST & GraphQL interactions.
type GitHubGateway interface {
	FetchRepositorySnapshot(ctx context.Context, installationID int64, owner, repo string) (domain.Repository, []domain.WorkflowFile, error)
	FetchRecentTelemetry(ctx context.Context, installationID int64, repo domain.Repository, maxRuns int) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent, domain.CacheSnapshot, map[string]bool, error)
	OpenSignedDraftPR(ctx context.Context, installationID int64, repo domain.Repository, branchName, filePath, expectedBlob, expectedBase string, patchedYAML []byte, commitMsg, prTitle, prBody string, stage BeforeDraftSend) (CreatedPR, error)
	UpdatePRBody(ctx context.Context, installationID int64, owner, repo string, prNumber int, body string) error
	PromoteDraftPRReady(ctx context.Context, installationID int64, owner, repo string, prNumber int) error
	ClosePRWithComment(ctx context.Context, installationID int64, owner, repo string, prNumber int, comment string) error
	RerunSingleWorkflow(ctx context.Context, installationID int64, owner, repo string, runID int64) error
	UpsertControlCenterIssue(ctx context.Context, installationID int64, owner, repo string, existingIssueNum int, title, body string) (int, error)
	DeleteCacheEntry(ctx context.Context, installationID int64, owner, repo string, cacheID int64) error
	CreatePRComment(ctx context.Context, installationID int64, owner, repo string, prNumber int, body string) error
	ListPullRequestFiles(ctx context.Context, installationID int64, owner, repo string, prNumber int) ([]string, error)
	FetchFileAtRef(ctx context.Context, installationID int64, owner, repo, path, ref string) ([]byte, error)
}

// LiveGatewayConfig configures authentication for GitHub.com or GitHub Enterprise (`*.ghe.com`).
type LiveGatewayConfig struct {
	BaseAPIURL    string // empty defaults to https://api.github.com
	GraphQLURL    string // empty defaults to https://api.github.com/graphql
	AppID         int64
	PrivateKeyPEM []byte
	PersonalToken string // optional fallback for CLI `trimci audit-github`
	HTTPClient    *http.Client
	RateLimiter   *ratelimit.Tracker
}

// AppInstallationInfo summarizes an active GitHub App installation.
type AppInstallationInfo struct {
	ID           int64  `json:"id"`
	AccountID    int64  `json:"account_id"`
	AccountLogin string `json:"account_login"`
	AccountType  string `json:"account_type"`
	AvatarURL    string `json:"avatar_url,omitempty"`
}

// RemoteRepositoryInfo summarizes a repository accessible via a GitHub App installation.
type RemoteRepositoryInfo struct {
	ID             int64  `json:"id"`
	InstallationID int64  `json:"installation_id"`
	FullName       string `json:"full_name"`
	Owner          string `json:"owner"`
	Name           string `json:"name"`
	DefaultBranch  string `json:"default_branch"`
	IsPrivate      bool   `json:"is_private"`
}

// LiveGitHubGateway implements GitHubGateway using `google/go-github/v88`, `ghinstallation/v2`, and signed GraphQL commits.
type LiveGitHubGateway struct {
	mu            sync.RWMutex
	cfg           LiveGatewayConfig
	logHTTPClient *http.Client
	appConfigured bool
}

// NewLiveGitHubGateway constructs a production GitHub REST + GraphQL gateway.
func NewLiveGitHubGateway(cfg LiveGatewayConfig) *LiveGitHubGateway {
	if cfg.RateLimiter == nil {
		cfg.RateLimiter = ratelimit.NewTracker(ratelimit.DefaultBackgroundReserve)
	}
	if cfg.GraphQLURL == "" {
		cfg.GraphQLURL = "https://api.github.com/graphql"
	}
	// External signed log URLs (Azure Blob SAS) MUST NOT inherit the GitHub Bearer token (which triggers
	// Azure 403 Multi-Auth failures and risks token leakage) and MUST enforce DNS-rebinding SSRF dial guards.
	logHC := cfg.HTTPClient
	if logHC == nil {
		logHC = guard.NewSSRFSafeHTTPClient(25 * time.Second)
	}
	cfg.PrivateKeyPEM = append([]byte(nil), cfg.PrivateKeyPEM...)
	return &LiveGitHubGateway{cfg: cfg, logHTTPClient: logHC, appConfigured: validAppKey(cfg.AppID, cfg.PrivateKeyPEM)}
}

// validAppKey parses signing material once when credentials enter the gateway.
func validAppKey(appID int64, key []byte) bool {
	if appID <= 0 || len(key) == 0 || len(key) > 64*1024 {
		return false
	}
	_, err := ghinstallation.NewAppsTransport(http.DefaultTransport, appID, key)
	return err == nil
}

// ConfigureAppIfUnset installs valid credentials without replacing an existing App.
func (g *LiveGitHubGateway) ConfigureAppIfUnset(appID int64, privateKeyPEM []byte) bool {
	if !validAppKey(appID, privateKeyPEM) {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.appConfigured || len(g.cfg.PrivateKeyPEM) > 0 || (g.cfg.AppID > 0 && g.cfg.AppID != appID) {
		return false
	}
	g.cfg.AppID = appID
	g.cfg.PrivateKeyPEM = append([]byte(nil), privateKeyPEM...)
	g.appConfigured = true
	return true
}

// ConfigureApp remains for callers configuring a previously empty gateway.
func (g *LiveGitHubGateway) ConfigureApp(appID int64, privateKeyPEM []byte) {
	g.ConfigureAppIfUnset(appID, privateKeyPEM)
}

// AppConfigured reports whether valid GitHub App signing material is loaded.
func (g *LiveGitHubGateway) AppConfigured() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.appConfigured
}

// ActiveAppID exposes the non-secret configured App identity.
func (g *LiveGitHubGateway) ActiveAppID() int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cfg.AppID
}

// VerifyInstallationAccess confirms that GitHub accepts the App key for this installation.
func (g *LiveGitHubGateway) VerifyInstallationAccess(ctx context.Context, installationID int64) error {
	cfg := g.snapshotConfig()
	if !g.AppConfigured() || installationID <= 0 {
		return fmt.Errorf("GitHub App signing is unavailable")
	}
	base := http.DefaultTransport
	if cfg.HTTPClient != nil && cfg.HTTPClient.Transport != nil {
		base = cfg.HTTPClient.Transport
	}
	transport, err := ghinstallation.New(base, cfg.AppID, installationID, cfg.PrivateKeyPEM)
	if err != nil {
		return fmt.Errorf("GitHub App signing is unavailable")
	}
	if cfg.BaseAPIURL != "" {
		transport.BaseURL = strings.TrimRight(cfg.BaseAPIURL, "/")
	}
	token, err := transport.Token(ctx)
	if err != nil || token == "" {
		return fmt.Errorf("GitHub App installation authentication failed")
	}
	return nil
}

// WithPersonalToken returns a shallow clone overriding PersonalToken for user-OAuth-backed calls.
func (g *LiveGitHubGateway) WithPersonalToken(token string) *LiveGitHubGateway {
	g.mu.RLock()
	cfg := g.cfg
	g.mu.RUnlock()
	cfg.PersonalToken = strings.TrimSpace(token)
	return NewLiveGitHubGateway(cfg)
}

func (g *LiveGitHubGateway) snapshotConfig() LiveGatewayConfig {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cfg
}

func (g *LiveGitHubGateway) appClient() (*github.Client, error) {
	cfg := g.snapshotConfig()
	if cfg.AppID <= 0 || len(cfg.PrivateKeyPEM) == 0 {
		return nil, apperr.New(apperr.CodeUnauthorized, "ghapp.appClient", "GitHub App credentials are not configured")
	}
	baseTransport := http.DefaultTransport
	if cfg.HTTPClient != nil && cfg.HTTPClient.Transport != nil {
		baseTransport = cfg.HTTPClient.Transport
	}
	atr, err := ghinstallation.NewAppsTransport(baseTransport, cfg.AppID, cfg.PrivateKeyPEM)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeUnauthorized, "ghapp.appClient", "failed creating GitHub App JWT transport", err)
	}
	if cfg.BaseAPIURL != "" {
		atr.BaseURL = strings.TrimRight(cfg.BaseAPIURL, "/")
	}
	hc := &http.Client{Transport: atr, Timeout: 20 * time.Second}
	opts := []github.ClientOptionsFunc{
		github.WithHTTPClient(hc),
		github.WithUserAgent("TrimCI-Autopilot/1.0"),
	}
	if cfg.BaseAPIURL != "" {
		opts = append(opts, github.WithEnterpriseURLs(cfg.BaseAPIURL, cfg.BaseAPIURL))
	}
	gh, err := github.NewClient(opts...)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidInput, "ghapp.appClient", "failed constructing GitHub App client", err)
	}
	return gh, nil
}

// FetchAppSlug queries `GET /app` using the App JWT to discover the GitHub App slug and HTML URL.
func (g *LiveGitHubGateway) FetchAppSlug(ctx context.Context) (slug, htmlURL string, err error) {
	gh, err := g.appClient()
	if err != nil {
		return "", "", err
	}
	app, _, gErr := gh.Apps.Get(ctx, "")
	if gErr != nil || app == nil {
		return "", "", apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchAppSlug", "failed reading GitHub App metadata", gErr)
	}
	return app.GetSlug(), app.GetHTMLURL(), nil
}

// ListAppInstallations lists active installations of this GitHub App via App JWT (`GET /app/installations`).
func (g *LiveGitHubGateway) ListAppInstallations(ctx context.Context) ([]AppInstallationInfo, error) {
	gh, err := g.appClient()
	if err != nil {
		return nil, err
	}
	var out []AppInstallationInfo
	for page := 1; page <= 3; page++ {
		insts, resp, lErr := gh.Apps.ListInstallations(ctx, &github.ListOptions{PerPage: 100, Page: page})
		if lErr != nil {
			return nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.ListAppInstallations", "failed listing GitHub App installations", lErr)
		}
		for _, inst := range insts {
			if inst == nil || inst.SuspendedAt != nil {
				continue
			}
			var accID int64
			var accLogin, accType, avatar string
			if acc := inst.GetAccount(); acc != nil {
				accID = acc.GetID()
				accLogin = acc.GetLogin()
				accType = acc.GetType()
				avatar = acc.GetAvatarURL()
			}
			if inst.GetID() > 0 && accLogin != "" {
				out = append(out, AppInstallationInfo{
					ID:           inst.GetID(),
					AccountID:    accID,
					AccountLogin: accLogin,
					AccountType:  accType,
					AvatarURL:    avatar,
				})
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
	}
	return out, nil
}

// ListInstallationRepositories lists repositories granted to a specific installation (`GET /installation/repositories`).
func (g *LiveGitHubGateway) ListInstallationRepositories(ctx context.Context, installationID int64) ([]RemoteRepositoryInfo, error) {
	if installationID <= 0 {
		return nil, apperr.New(apperr.CodeInvalidInput, "ghapp.ListInstallationRepositories", "invalid installation ID")
	}
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return nil, err
	}
	var out []RemoteRepositoryInfo
	for page := 1; page <= 3; page++ {
		res, resp, lErr := gh.Apps.ListRepos(ctx, &github.ListOptions{PerPage: 100, Page: page})
		g.recordRate(installationID, resp)
		if lErr != nil || res == nil {
			return nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.ListInstallationRepositories", "failed listing installation repositories", lErr)
		}
		for _, r := range res.Repositories {
			if r == nil || r.GetFullName() == "" {
				continue
			}
			owner, name, _ := strings.Cut(r.GetFullName(), "/")
			branch := r.GetDefaultBranch()
			if branch == "" {
				branch = "main"
			}
			out = append(out, RemoteRepositoryInfo{
				ID:             r.GetID(),
				InstallationID: installationID,
				FullName:       r.GetFullName(),
				Owner:          owner,
				Name:           name,
				DefaultBranch:  branch,
				IsPrivate:      r.GetPrivate(),
			})
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
	}
	return out, nil
}

func (g *LiveGitHubGateway) clientFor(installationID int64) (*github.Client, *http.Client, error) {
	return g.clientWithTransport(installationID, nil)
}

func (g *LiveGitHubGateway) clientWithTransport(installationID int64, wrap func(http.RoundTripper) http.RoundTripper) (*github.Client, *http.Client, error) {
	cfg := g.snapshotConfig()
	baseTransport := http.DefaultTransport
	if cfg.HTTPClient != nil && cfg.HTTPClient.Transport != nil {
		baseTransport = cfg.HTTPClient.Transport
	}

	var hc *http.Client
	if cfg.AppID > 0 && len(cfg.PrivateKeyPEM) > 0 && installationID > 0 {
		itr, err := ghinstallation.New(baseTransport, cfg.AppID, installationID, cfg.PrivateKeyPEM)
		if err != nil {
			return nil, nil, apperr.Wrap(apperr.CodeUnauthorized, "ghapp.clientFor", "failed creating GitHub App installation transport", err)
		}
		if cfg.BaseAPIURL != "" {
			itr.BaseURL = strings.TrimRight(cfg.BaseAPIURL, "/")
		}
		hc = &http.Client{Transport: itr, Timeout: 25 * time.Second}
	} else {
		hc = &http.Client{Transport: &tokenTransport{base: baseTransport, token: cfg.PersonalToken}, Timeout: 25 * time.Second}
	}

	if wrap != nil {
		hc.Transport = wrap(hc.Transport)
	}
	opts := []github.ClientOptionsFunc{
		github.WithHTTPClient(hc),
		github.WithMaxSecondaryRateLimitRetryAfterDuration(30 * time.Second),
		github.WithUserAgent("TrimCI-Autopilot/1.0"),
	}
	if cfg.BaseAPIURL != "" {
		opts = append(opts, github.WithEnterpriseURLs(cfg.BaseAPIURL, cfg.BaseAPIURL))
	}
	gh, err := github.NewClient(opts...)
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeInvalidInput, "ghapp.clientFor", "failed constructing GitHub client", err)
	}
	return gh, hc, nil
}

func (g *LiveGitHubGateway) recordRate(installationID int64, resp *github.Response) {
	cfg := g.snapshotConfig()
	if resp == nil || cfg.RateLimiter == nil {
		return
	}
	cfg.RateLimiter.UpdateFromGitHubHeaders(installationID, resp.Rate.Remaining, resp.Rate.Reset.Time)
}

// FetchRepositorySnapshot inspects repository metadata, root lockfiles, `.trimci.yml`, `.github/workflows/*`,
// and Branch Protection / Repository Rulesets in minimal API calls.
func (g *LiveGitHubGateway) FetchRepositorySnapshot(
	ctx context.Context,
	installationID int64,
	owner, repoName string,
) (repo domain.Repository, workflows []domain.WorkflowFile, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.LiveGitHubGateway.FetchRepositorySnapshot",
		slog.String("repo", owner+"/"+repoName),
	)
	defer span.End(&err)

	gh, _, cErr := g.clientFor(installationID)
	if cErr != nil {
		return domain.Repository{}, nil, cErr
	}

	ghRepo, resp, rErr := gh.Repositories.Get(ctx, owner, repoName)
	g.recordRate(installationID, resp)
	if rErr != nil {
		return domain.Repository{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchRepositorySnapshot", "failed fetching repository metadata", rErr)
	}

	defaultBranch := ghRepo.GetDefaultBranch()
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	repo = domain.Repository{
		ID:             ghRepo.GetID(),
		InstallationID: installationID,
		FullName:       ghRepo.GetFullName(),
		DefaultBranch:  defaultBranch,
		IsPrivate:      ghRepo.GetPrivate(),
		IsEnabled:      true,
		Config:         domain.DefaultRepoConfig(),
		CreatedAt:      time.Now().UTC(),
	}
	if owner := ghRepo.GetOwner(); owner != nil {
		repo.OwnerGitHubID = owner.GetID()
	}

	// Single Git Tree call inspects root lockfiles, .yarn/cache Zero-Installs, .trimci.yml, and .github/workflows/*.yml!
	tree, tResp, tErr := gh.Git.GetTree(ctx, owner, repoName, defaultBranch, true)
	g.recordRate(installationID, tResp)
	if tErr != nil && tResp != nil && tResp.StatusCode == http.StatusConflict {
		// Newly initialized empty Git repository (0 commits) — onboard cleanly with 0 workflows.
		return repo, nil, nil
	}
	if tErr != nil || tree == nil {
		return domain.Repository{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchRepositorySnapshot", "Could not read the complete workflow tree.", tErr)
	}
	hasActionLock := false
	if tree.GetTruncated() {
		// Large monorepo (>100k tree entries): list .github/workflows directly.
		_, dirItems, dirResp, dirErr := gh.Repositories.GetContents(ctx, owner, repoName, ".github/workflows", &github.RepositoryContentGetOptions{Ref: defaultBranch})
		g.recordRate(installationID, dirResp)
		if dirErr != nil && (dirResp == nil || dirResp.StatusCode != http.StatusNotFound) {
			return domain.Repository{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchRepositorySnapshot", "Could not read the complete workflow tree.", dirErr)
		}
		for _, item := range dirItems {
			if item == nil || item.GetType() != "file" {
				continue
			}
			wfPath := item.GetPath()
			if wfPath == actionLockPath {
				hasActionLock = true
			}
			if !strings.HasSuffix(wfPath, ".yml") && !strings.HasSuffix(wfPath, ".yaml") {
				continue
			}
			rawYAML, sha, fErr := fetchRawRepoFile(ctx, gh, owner, repoName, wfPath, defaultBranch)
			if fErr != nil {
				return domain.Repository{}, nil, fErr
			}
			workflows = append(workflows, domain.WorkflowFile{
				ID:           obs.NewID("wf"),
				RepoID:       repo.ID,
				Path:         wfPath,
				ContentSHA:   sha,
				RawYAML:      rawYAML,
				LastSyncedAt: time.Now().UTC(),
			})
		}
	} else {
		var workflowPaths []string
		configFile := ""
		for _, entry := range tree.Entries {
			p := entry.GetPath()
			switch p {
			case actionLockPath:
				hasActionLock = entry.GetType() == "blob"
			case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock",
				"requirements.txt", "poetry.lock", "uv.lock", "go.sum", "Cargo.lock":
				repo.RootLockfiles = append(repo.RootLockfiles, p)
			case ".trimci.yml", ".trimci.yaml":
				configFile = p
			}
			if strings.HasPrefix(p, ".yarn/cache/") {
				repo.HasYarnZeroInstall = true
			}
			if strings.HasPrefix(p, ".github/workflows/") &&
				(strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml")) &&
				entry.GetType() == "blob" {
				workflowPaths = append(workflowPaths, p)
			}
		}

		if configFile != "" {
			if rawCfg, _, cfgErr := fetchRawRepoFile(ctx, gh, owner, repoName, configFile, defaultBranch); cfgErr == nil {
				if parsedCfg, pErr := domain.ParseRepoConfig(rawCfg); pErr == nil {
					repo.Config = parsedCfg
				}
			}
		}

		for _, wfPath := range workflowPaths {
			rawYAML, sha, fErr := fetchRawRepoFile(ctx, gh, owner, repoName, wfPath, defaultBranch)
			if fErr != nil {
				return domain.Repository{}, nil, fErr
			}
			workflows = append(workflows, domain.WorkflowFile{
				ID:           obs.NewID("wf"),
				RepoID:       repo.ID,
				Path:         wfPath,
				ContentSHA:   sha,
				RawYAML:      rawYAML,
				LastSyncedAt: time.Now().UTC(),
			})
		}
	}

	if hasActionLock {
		if raw, _, err := fetchRawRepoFile(ctx, gh, owner, repoName, actionLockPath, defaultBranch); err == nil {
			AttachActionLocks(workflows, raw)
		}
	}

	// Best-effort Branch Protection + Repository Rulesets governance check (requires repo admin/read perms; safe fallback on 403/404).
	if prot, pResp, pErr := gh.Repositories.GetBranchProtection(ctx, owner, repoName, defaultBranch); pErr == nil && prot != nil {
		g.recordRate(installationID, pResp)
		if prot.RequiredStatusChecks != nil && prot.RequiredStatusChecks.Checks != nil {
			for _, ch := range *prot.RequiredStatusChecks.Checks {
				if ch != nil && ch.Context != "" {
					repo.Governance.RequiredStatusChecks = append(repo.Governance.RequiredStatusChecks, ch.Context)
				}
			}
		}
	}
	if sig, _, sErr := gh.Repositories.GetSignaturesProtectedBranch(ctx, owner, repoName, defaultBranch); sErr == nil && sig != nil {
		repo.Governance.RequireSignedCommits = sig.GetEnabled()
	}

	return repo, workflows, nil
}

func fetchRawRepoFile(ctx context.Context, gh *github.Client, owner, repo, path, ref string) ([]byte, string, error) {
	fc, _, resp, err := gh.Repositories.GetContents(ctx, owner, repo, path, &github.RepositoryContentGetOptions{Ref: ref})
	if err != nil || fc == nil {
		if resp == nil || resp.StatusCode != http.StatusNotFound {
			return nil, "", apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.fetchRawRepoFile", "GitHub file request failed", err)
		}
		return nil, "", apperr.Wrap(apperr.CodeNotFound, "ghapp.fetchRawRepoFile", "failed reading "+path, err)
	}
	contentStr, cErr := fc.GetContent()
	if cErr != nil {
		return nil, "", apperr.Wrap(apperr.CodeInternal, "ghapp.fetchRawRepoFile", "failed decoding base64 content", cErr)
	}
	return []byte(contentStr), fc.GetSHA(), nil
}

func runFromGitHub(repo domain.Repository, wr *github.WorkflowRun) domain.WorkflowRun {
	// Missing repository metadata on a PR is ambiguous; treat it as untrusted fork data.
	prEvent := wr.GetEvent() == "pull_request" || wr.GetEvent() == "pull_request_target"
	isFork := prEvent && (wr.HeadRepository == nil || wr.Repository == nil || wr.HeadRepository.GetID() <= 0 || wr.Repository.GetID() <= 0 || wr.HeadRepository.GetID() != wr.Repository.GetID())
	var prNum int
	if len(wr.PullRequests) == 1 && wr.PullRequests[0] != nil {
		prNum = wr.PullRequests[0].GetNumber()
	}
	return domain.WorkflowRun{
		ID:           wr.GetID(),
		RepoID:       repo.ID,
		WorkflowID:   wr.GetWorkflowID(),
		WorkflowPath: wr.GetPath(),
		Event:        wr.GetEvent(),
		HeadBranch:   wr.GetHeadBranch(),
		HeadSHA:      wr.GetHeadSHA(),
		PRNumber:     prNum,
		IsForkPR:     isFork,
		RunAttempt:   max(1, wr.GetRunAttempt()),
		Status:       wr.GetStatus(),
		Conclusion:   wr.GetConclusion(),
		CreatedAt:    wr.GetCreatedAt().Time,
		StartedAt:    wr.GetRunStartedAt().Time,
		CompletedAt:  wr.GetUpdatedAt().Time,
	}
}

// compatiblePriorAttempt rejects incomplete or ambiguous retry metadata before sampling logs.
func compatiblePriorAttempt(repo domain.Repository, current domain.WorkflowRun, prior *github.WorkflowRun) bool {
	if prior == nil || current.HeadSHA == "" || current.RunAttempt < 2 {
		return false
	}
	p := runFromGitHub(repo, prior)
	return !p.IsForkPR && !current.IsForkPR && p.ID == current.ID && p.RunAttempt == current.RunAttempt-1 && p.Status == "completed" && p.HeadSHA == current.HeadSHA && p.HeadBranch == current.HeadBranch && p.Event == current.Event && p.WorkflowID == current.WorkflowID
}

func jobFromGitHub(ctx context.Context, repo domain.Repository, dRun domain.WorkflowRun, gj *github.WorkflowJob) (domain.WorkflowJob, bool) {
	spec := pricing.ResolveRunnerSpec(ctx, gj.Labels, repo.IsPrivate, repo.Config.CustomRunnerRatesPerMin)
	durSec := pricing.SafeDurationSeconds(gj.GetStartedAt().Time, gj.GetCompletedAt().Time)
	billed := pricing.BilledMinutesFromSeconds(durSec)

	var steps []domain.JobStep
	hasCacheStep := false
	for _, gs := range gj.Steps {
		if gs == nil {
			continue
		}
		sName := gs.GetName()
		if strings.Contains(strings.ToLower(sName), "cache") || strings.Contains(strings.ToLower(sName), "setup-") {
			hasCacheStep = true
		}
		steps = append(steps, domain.JobStep{
			Number:          int(gs.GetNumber()),
			Name:            sName,
			Conclusion:      gs.GetConclusion(),
			DurationSeconds: pricing.SafeDurationSeconds(gs.GetStartedAt().Time, gs.GetCompletedAt().Time),
		})
	}

	dJob := domain.WorkflowJob{
		ID:               gj.GetID(),
		RunID:            dRun.ID,
		RunAttempt:       dRun.RunAttempt,
		RepoID:           repo.ID,
		WorkflowID:       dRun.WorkflowID,
		Name:             gj.GetName(),
		RunnerLabels:     gj.Labels,
		RunnerName:       gj.GetRunnerName(),
		OS:               spec.OS,
		Arch:             spec.Arch,
		VCPUEstimate:     spec.VCPU,
		IsForkPR:         dRun.IsForkPR,
		Status:           gj.GetStatus(),
		Conclusion:       gj.GetConclusion(),
		DurationSeconds:  durSec,
		BilledMinutes:    billed,
		RatePerMinUSD:    spec.RatePerMinUSD,
		RateKnown:        spec.RateKnown,
		EstimatedCostUSD: float64(billed) * spec.RatePerMinUSD,
		Steps:            steps,
		StartedAt:        gj.GetStartedAt().Time,
		CompletedAt:      gj.GetCompletedAt().Time,
	}

	return dJob, hasCacheStep
}

// FetchCompletedRun reads metadata and all jobs for one delivery. It never opens
// pull requests, analyzes logs, or changes the repository. Incomplete runs must
// not enter the post-merge cost comparison.
func (g *LiveGitHubGateway) FetchCompletedRun(ctx context.Context, repo domain.Repository, runID int64) (domain.WorkflowRun, []domain.WorkflowJob, error) {
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !ok || runID <= 0 {
		return domain.WorkflowRun{}, nil, apperr.New(apperr.CodeInvalidInput, "ghapp.FetchCompletedRun", "invalid repository or run")
	}
	gh, _, err := g.clientFor(repo.InstallationID)
	if err != nil {
		return domain.WorkflowRun{}, nil, err
	}
	wr, resp, err := gh.Actions.GetWorkflowRunByID(ctx, owner, name, runID)
	g.recordRate(repo.InstallationID, resp)
	if err != nil {
		return domain.WorkflowRun{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchCompletedRun", "could not read the workflow run", err)
	}
	if wr == nil || wr.GetID() != runID || wr.GetStatus() != "completed" || IsTrimCIBotBranch(wr.GetHeadBranch()) {
		return domain.WorkflowRun{}, nil, nil
	}
	run := runFromGitHub(repo, wr)
	var jobs []domain.WorkflowJob
	sampled := 0
	for page := 1; page != 0; {
		result, response, err := gh.Actions.ListWorkflowJobs(ctx, owner, name, runID, &github.ListWorkflowJobsOptions{Filter: "latest", ListOptions: github.ListOptions{PerPage: 100, Page: page}})
		g.recordRate(repo.InstallationID, response)
		if err != nil || result == nil {
			return domain.WorkflowRun{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchCompletedRun", "could not read all workflow jobs", err)
		}
		for _, gj := range result.Jobs {
			if gj == nil || gj.GetRunID() != runID || gj.GetStatus() != "completed" || int(gj.GetRunAttempt()) != run.RunAttempt {
				return domain.WorkflowRun{}, nil, apperr.New(apperr.CodeUpstreamGitHub, "ghapp.FetchCompletedRun", "workflow jobs changed during collection")
			}
			job, hasCache := jobFromGitHub(ctx, repo, run, gj)
			if !run.IsForkPR && sampled < 6 && (hasCache || job.Conclusion == "failure") {
				sampled++
				if u, lr, le := gh.Actions.GetWorkflowJobLogs(ctx, owner, name, job.ID, 2); le == nil && u != nil {
					g.recordRate(repo.InstallationID, lr)
					if parsed, ok := streamAndParseSignedLogURL(ctx, g.logHTTPClient, u.String(), logparser.LogContext{RepoID: repo.ID, WorkflowID: run.WorkflowID, JobID: job.ID, JobName: job.Name}); ok {
						job.Signals = parsed.Signals
						job.Probe = parsed.Probe
					}
				}
			}
			jobs = append(jobs, job)
		}
		page = response.NextPage
		if page == 0 && int(result.GetTotalCount()) != len(jobs) {
			return domain.WorkflowRun{}, nil, apperr.New(apperr.CodeUpstreamGitHub, "ghapp.FetchCompletedRun", "incomplete job list")
		}
	}
	return run, jobs, nil
}

var errActionsUnavailable = errors.New("GitHub Actions run history unavailable")

// FetchRecentTelemetry performs a bounded, rate-limit-aware 14-day backfill of workflow runs, jobs,
// stratified log samples (max 8 logs sampled to protect quota), cache storage snapshot, and open PR refs.
func (g *LiveGitHubGateway) FetchRecentTelemetry(
	ctx context.Context,
	installationID int64,
	repo domain.Repository,
	maxRuns int,
) (runs []domain.WorkflowRun, jobs []domain.WorkflowJob, cacheEvents []domain.CacheEvent, cacheSnap domain.CacheSnapshot, openPRRefs map[string]bool, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.LiveGitHubGateway.FetchRecentTelemetry",
		slog.String("repo", repo.FullName),
		slog.Int("max_runs", maxRuns),
	)
	defer span.End(&err)

	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return nil, nil, nil, domain.CacheSnapshot{}, nil, apperr.New(apperr.CodeInvalidInput, "ghapp.FetchRecentTelemetry", "invalid repo full_name")
	}
	owner, repoName := parts[0], parts[1]
	if maxRuns <= 0 {
		maxRuns = 30
	}
	if maxRuns > 100 {
		maxRuns = 100
	}

	cfg := g.snapshotConfig()
	gh, _, cErr := g.clientFor(installationID)
	if cErr != nil {
		return nil, nil, nil, domain.CacheSnapshot{}, nil, cErr
	}

	// 1. Fetch recent completed workflow runs
	wfRuns, resp, rErr := gh.Actions.ListRepositoryWorkflowRuns(ctx, owner, repoName, &github.ListWorkflowRunsOptions{
		Status:      "completed",
		ListOptions: github.ListOptions{PerPage: maxRuns},
	})
	g.recordRate(installationID, resp)
	if rErr != nil {
		if resp != nil && (resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusNotFound) {
			return nil, nil, nil, domain.CacheSnapshot{}, nil, errActionsUnavailable
		}
		return nil, nil, nil, domain.CacheSnapshot{}, nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.FetchRecentTelemetry", "failed listing workflow runs", rErr)
	}

	if wfRuns == nil {
		return nil, nil, nil, domain.CacheSnapshot{}, nil, fmt.Errorf("GitHub returned no workflow run listing")
	}

	sampledLogs := 0
	const maxStratifiedLogs = 6
	previousLookups := 0

	if wfRuns != nil {
		for _, wr := range wfRuns.WorkflowRuns {
			if wr == nil || IsTrimCIBotBranch(wr.GetHeadBranch()) {
				continue
			}
			dRun := runFromGitHub(repo, wr)

			// Check adaptive rate-limit reserve before fetching per-run jobs.
			if cfg.RateLimiter != nil {
				if ok, _ := cfg.RateLimiter.AllowBackgroundWork(installationID, time.Now().UTC()); !ok {
					dRun.JobsIncomplete = true
					runs = append(runs, dRun)
					continue
				}
			}

			ghJobs, jResp, jErr := gh.Actions.ListWorkflowJobs(ctx, owner, repoName, dRun.ID, &github.ListWorkflowJobsOptions{
				Filter:      "latest",
				ListOptions: github.ListOptions{PerPage: 100},
			})
			g.recordRate(installationID, jResp)
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, domain.CacheSnapshot{}, nil, err
			}
			if jErr != nil || ghJobs == nil || int(ghJobs.GetTotalCount()) > len(ghJobs.Jobs) {
				dRun.JobsIncomplete = true
				runs = append(runs, dRun)
				continue
			}
			for _, gj := range ghJobs.Jobs {
				if gj == nil || gj.GetRunID() != dRun.ID || int(gj.GetRunAttempt()) != dRun.RunAttempt || gj.GetStatus() != "completed" {
					dRun.JobsIncomplete = true
				}
			}
			runs = append(runs, dRun)

			for _, gj := range ghJobs.Jobs {
				if gj == nil || gj.GetRunID() != dRun.ID || int(gj.GetRunAttempt()) != dRun.RunAttempt || gj.GetStatus() != "completed" {
					continue
				}
				dJob, hasCacheStep := jobFromGitHub(ctx, repo, dRun, gj)

				// Stratified zero-disk log sampling for cache hit/miss & Tier-2 probe extraction!
				if (hasCacheStep || dJob.Conclusion == "failure") && !dRun.IsForkPR && sampledLogs < maxStratifiedLogs {
					sampledLogs++
					if logURL, lResp, lErr := gh.Actions.GetWorkflowJobLogs(ctx, owner, repoName, dJob.ID, 2); lErr == nil && logURL != nil {
						g.recordRate(installationID, lResp)
						if parsedLog, ok := streamAndParseSignedLogURL(ctx, g.logHTTPClient, logURL.String(), logparser.LogContext{
							RepoID:     repo.ID,
							WorkflowID: dRun.WorkflowID,
							JobID:      dJob.ID,
							JobName:    dJob.Name,
						}); ok {
							cacheEvents = append(cacheEvents, parsedLog.CacheEvents...)
							dJob.Signals = parsedLog.Signals
							if parsedLog.Probe != nil {
								dJob.Probe = parsedLog.Probe
							}
						}
					}
				}

				jobs = append(jobs, dJob)
			}
			// Bound historical lookups to the immediately preceding attempt of at most four runs.
			// Each job has its own GitHub ID and attempt, so these do not duplicate latest jobs.
			if dRun.RunAttempt > 1 && !dRun.IsForkPR && previousLookups < 4 {
				previousLookups++
				prior, rr, pe := gh.Actions.GetWorkflowRunAttempt(ctx, owner, repoName, dRun.ID, dRun.RunAttempt-1, nil)
				g.recordRate(installationID, rr)
				if pe == nil && compatiblePriorAttempt(repo, dRun, prior) {
					pr := runFromGitHub(repo, prior)
					pj, jr, je := gh.Actions.ListWorkflowJobsAttempt(ctx, owner, repoName, dRun.ID, int64(pr.RunAttempt), &github.ListOptions{PerPage: 100})
					g.recordRate(installationID, jr)
					if je == nil && pj != nil && int(pj.GetTotalCount()) <= len(pj.Jobs) {
						runs = append(runs, pr)
						for _, gj := range pj.Jobs {
							if gj == nil || gj.GetRunID() != pr.ID || int(gj.GetRunAttempt()) != pr.RunAttempt || gj.GetStatus() != "completed" {
								continue
							}
							dj, _ := jobFromGitHub(ctx, repo, pr, gj)
							if dj.Conclusion == "failure" && sampledLogs < maxStratifiedLogs {
								sampledLogs++
								if u, lr, le := gh.Actions.GetWorkflowJobLogs(ctx, owner, repoName, dj.ID, 2); le == nil && u != nil {
									g.recordRate(installationID, lr)
									if parsed, ok := streamAndParseSignedLogURL(ctx, g.logHTTPClient, u.String(), logparser.LogContext{RepoID: repo.ID, WorkflowID: pr.WorkflowID, JobID: dj.ID, JobName: dj.Name}); ok {
										dj.Signals = parsed.Signals
									}
								}
							}
							jobs = append(jobs, dj)
						}
					}
				}
			}
		}
	}

	// 2. Best-effort Cache Storage Snapshot (gracefully skipped on public unauthenticated calls returning 403/404)
	cacheSnap = domain.CacheSnapshot{RepoID: repo.ID, CapturedAt: time.Now().UTC()}
	if cachesList, cResp, cacheErr := gh.Actions.ListCaches(ctx, owner, repoName, &github.ActionsCacheListOptions{
		ListOptions: github.ListOptions{PerPage: 100},
	}); cacheErr == nil && cachesList != nil {
		g.recordRate(installationID, cResp)
		cacheSnap.ActiveCount = cachesList.GetTotalCount()
		for _, ac := range cachesList.ActionsCaches {
			if ac == nil {
				continue
			}
			sz := ac.GetSizeInBytes()
			cacheSnap.ActiveSizeBytes += sz
			cacheSnap.Entries = append(cacheSnap.Entries, domain.CacheEntryMeta{
				ID:             ac.GetID(),
				Ref:            ac.GetRef(),
				Key:            ac.GetKey(),
				SizeInBytes:    sz,
				CreatedAt:      ac.GetCreatedAt().Time,
				LastAccessedAt: ac.GetLastAccessedAt().Time,
			})
		}
	}

	// 3. Open PR refs for safe Cache Garbage Collection
	openPRRefs = nil
	if prs, pResp, prErr := gh.PullRequests.List(ctx, owner, repoName, &github.PullRequestListOptions{
		State:       "open",
		ListOptions: github.ListOptions{PerPage: 50},
	}); prErr == nil && pResp != nil && pResp.NextPage == 0 {
		openPRRefs = make(map[string]bool)
		g.recordRate(installationID, pResp)
		for _, pr := range prs {
			if pr != nil {
				openPRRefs[fmt.Sprintf("refs/pull/%d/merge", pr.GetNumber())] = true
				if b := pr.GetHead().GetRef(); b != "" {
					openPRRefs["refs/heads/"+b] = true
				}
			}
		}
	}

	return runs, jobs, cacheEvents, cacheSnap, openPRRefs, nil
}

// streamAndParseSignedLogURL streams a signed Azure Blob job log URL directly in memory,
// handling `410 Gone` expired retention logs cleanly without failing the backfill.
func streamAndParseSignedLogURL(ctx context.Context, hc *http.Client, urlStr string, meta logparser.LogContext) (logparser.ParseResult, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return logparser.ParseResult{}, false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return logparser.ParseResult{}, false
	}
	defer resp.Body.Close()

	// Gracefully skip 410 Gone (expired GitHub log retention window) or non-200 responses!
	if resp.StatusCode == http.StatusGone || resp.StatusCode != http.StatusOK {
		return logparser.ParseResult{}, false
	}
	res, pErr := logparser.ParseRawLogStream(ctx, resp.Body, meta)
	if pErr != nil {
		return logparser.ParseResult{}, false
	}
	return res, true
}

// OpenSignedDraftPR creates a feature branch, pushes a GitHub-signed `Verified` commit via GraphQL
// `createCommitOnBranch`, and opens a `draft: true` PR (suppressing CODEOWNERS notifications!).
func (g *LiveGitHubGateway) OpenSignedDraftPR(
	ctx context.Context,
	installationID int64,
	repo domain.Repository,
	branchName, filePath, expectedBlob, expectedBase string,
	patchedYAML []byte,
	commitMsg, prTitle, prBody string,
	stage BeforeDraftSend,
) (created CreatedPR, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.LiveGitHubGateway.OpenSignedDraftPR",
		slog.String("repo", repo.FullName),
		slog.String("branch", branchName),
	)
	defer span.End(&err)

	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return CreatedPR{}, apperr.New(apperr.CodeInvalidInput, "ghapp.OpenSignedDraftPR", "invalid repo full_name")
	}
	owner, repoName := parts[0], parts[1]

	gh, hc, cErr := g.clientFor(installationID)
	if cErr != nil {
		return CreatedPR{}, cErr
	}

	// 1. Resolve current HEAD SHA of default branch
	baseRef, resp, rErr := gh.Git.GetRef(ctx, owner, repoName, "refs/heads/"+repo.DefaultBranch)
	g.recordRate(installationID, resp)
	if rErr != nil || baseRef == nil || baseRef.Object == nil {
		return CreatedPR{}, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.OpenSignedDraftPR", "failed resolving default branch HEAD", rErr)
	}
	baseSHA := baseRef.Object.GetSHA()

	if expectedBase != "" && baseSHA != expectedBase {
		return CreatedPR{}, ErrDraftChanged
	}
	if installationID <= 0 || installationID != repo.InstallationID || !gitObject.MatchString(baseSHA) || !gitObject.MatchString(expectedBlob) || !workflowPath.MatchString(filePath) || !IsTrimCIBotBranch(branchName) {
		return CreatedPR{}, errors.New("unverified draft source or installation")
	}
	original, blob, err := fetchRawRepoFile(ctx, gh, owner, repoName, filePath, baseSHA)
	if err != nil || blob != expectedBlob || bytes.Equal(original, patchedYAML) || len(patchedYAML) == 0 {
		return CreatedPR{}, errors.New("draft source changed or patch empty")
	}
	// 2. Create topic branch `refs/heads/trimci/opt-*`
	_, cResp, brErr := gh.Git.CreateRef(ctx, owner, repoName, github.CreateRef{
		Ref: "refs/heads/" + branchName,
		SHA: baseSHA,
	})
	g.recordRate(installationID, cResp)
	if brErr != nil {
		return CreatedPR{}, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.OpenSignedDraftPR", "failed creating optimization branch", brErr)
	}

	// 3. Commit via GraphQL `createCommitOnBranch` so GitHub cryptographically signs the commit ("Verified" badge)!
	commitSHA, gqlErr := g.createSignedCommitGraphQL(ctx, hc, repo.FullName, branchName, baseSHA, filepath.ToSlash(filePath), patchedYAML, commitMsg)
	if gqlErr != nil {
		return CreatedPR{}, gqlErr
	}

	if !gitObject.MatchString(commitSHA) {
		return CreatedPR{}, errors.New("missing signed commit identity")
	}
	current, resp, err := gh.Git.GetRef(ctx, owner, repoName, "refs/heads/"+repo.DefaultBranch)
	g.recordRate(installationID, resp)
	if err != nil || current.GetObject().GetSHA() != baseSHA {
		return CreatedPR{}, errors.New("draft base changed after commit")
	}
	// 4. Open Pull Request strictly with `Draft: true` so CODEOWNERS are NOT spammed before live CI verification!
	if err := stage(baseSHA, commitSHA); err != nil {
		return CreatedPR{}, err
	}
	draftTrue := true
	pr, pResp, prErr := gh.PullRequests.Create(ctx, owner, repoName, &github.NewPullRequest{
		Title: github.Ptr(prTitle),
		Head:  github.Ptr(branchName),
		Base:  github.Ptr(repo.DefaultBranch),
		Body:  github.Ptr(prBody),
		Draft: &draftTrue,
	})
	g.recordRate(installationID, pResp)
	if prErr != nil || pr == nil {
		pr, err = reconcileReceipt(ctx, gh, owner, repoName, repo.ID, branchName, commitSHA, baseSHA, bodyDigest(prBody))
		if err != nil {
			return CreatedPR{}, err
		}
	}
	if !matchesReceipt(pr, repo.ID, branchName, commitSHA, baseSHA, bodyDigest(prBody)) {
		return CreatedPR{}, errors.New("draft receipt could not be verified")
	}
	return CreatedPR{
		Number:     pr.GetNumber(),
		NodeID:     pr.GetNodeID(),
		HeadSHA:    commitSHA,
		BranchName: branchName,
		HTMLURL:    pr.GetHTMLURL(),
	}, nil
}

func (g *LiveGitHubGateway) createSignedCommitGraphQL(
	ctx context.Context,
	hc *http.Client,
	repoFullName, branchName, expectedHeadOID, path string,
	content []byte,
	headline string,
) (string, error) {
	const mutation = `mutation CreateSignedCommit($input: CreateCommitOnBranchInput!) {
		createCommitOnBranch(input: $input) {
			commit { oid }
		}
	}`
	vars := map[string]any{
		"input": map[string]any{
			"branch": map[string]any{
				"repositoryNameWithOwner": repoFullName,
				"branchName":              branchName,
			},
			"message": map[string]any{
				"headline": headline,
			},
			"fileChanges": map[string]any{
				"additions": []map[string]any{{
					"path":     path,
					"contents": base64.StdEncoding.EncodeToString(content),
				}},
			},
			"expectedHeadOid": expectedHeadOID,
		},
	}

	var out struct {
		Data struct {
			CreateCommitOnBranch struct {
				Commit struct {
					OID string `json:"oid"`
				} `json:"commit"`
			} `json:"createCommitOnBranch"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := g.execGraphQL(ctx, hc, mutation, vars, &out); err != nil {
		return "", err
	}
	if len(out.Errors) > 0 {
		return "", apperr.New(apperr.CodeUpstreamGitHub, "ghapp.createSignedCommitGraphQL", out.Errors[0].Message)
	}
	return out.Data.CreateCommitOnBranch.Commit.OID, nil
}

// PromoteDraftPRReady executes GraphQL `markPullRequestReadyForReview` ONLY after live CI proves real savings.
func (g *LiveGitHubGateway) PromoteDraftPRReady(ctx context.Context, installationID int64, owner, repo string, prNumber int) (err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.LiveGitHubGateway.PromoteDraftPRReady", slog.Int("pr", prNumber))
	defer span.End(&err)

	gh, hc, cErr := g.clientFor(installationID)
	if cErr != nil {
		return cErr
	}
	pr, resp, gErr := gh.PullRequests.Get(ctx, owner, repo, prNumber)
	g.recordRate(installationID, resp)
	if gErr != nil || pr == nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.PromoteDraftPRReady", "failed fetching PR node ID", gErr)
	}

	const mutation = `mutation MarkReady($input: MarkPullRequestReadyForReviewInput!) {
		markPullRequestReadyForReview(input: $input) {
			pullRequest { isDraft }
		}
	}`
	vars := map[string]any{
		"input": map[string]any{"pullRequestId": pr.GetNodeID()},
	}
	var out struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if qErr := g.execGraphQL(ctx, hc, mutation, vars, &out); qErr != nil {
		return qErr
	}
	if len(out.Errors) > 0 {
		return apperr.New(apperr.CodeUpstreamGitHub, "ghapp.PromoteDraftPRReady", out.Errors[0].Message)
	}
	return nil
}

func (g *LiveGitHubGateway) UpdatePRBody(ctx context.Context, installationID int64, owner, repo string, prNumber int, body string) error {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return err
	}
	_, resp, uErr := gh.PullRequests.Edit(ctx, owner, repo, prNumber, &github.PullRequest{Body: github.Ptr(body)})
	g.recordRate(installationID, resp)
	if uErr != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.UpdatePRBody", "failed updating PR body", uErr)
	}
	return nil
}

func (g *LiveGitHubGateway) ClosePRWithComment(ctx context.Context, installationID int64, owner, repo string, prNumber int, comment string) error {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(comment) != "" {
		_, cResp, _ := gh.Issues.CreateComment(ctx, owner, repo, prNumber, &github.IssueComment{Body: github.Ptr(comment)})
		g.recordRate(installationID, cResp)
	}
	closed := "closed"
	_, resp, uErr := gh.PullRequests.Edit(ctx, owner, repo, prNumber, &github.PullRequest{State: &closed})
	g.recordRate(installationID, resp)
	if uErr != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.ClosePRWithComment", "failed closing PR", uErr)
	}
	return nil
}

func (g *LiveGitHubGateway) RerunSingleWorkflow(ctx context.Context, installationID int64, owner, repo string, runID int64) error {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return err
	}
	resp, rErr := gh.Actions.RerunWorkflowByID(ctx, owner, repo, runID)
	g.recordRate(installationID, resp)
	if rErr != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.RerunSingleWorkflow", "failed triggering Pass-2 warm-cache rerun", rErr)
	}
	return nil
}

func (g *LiveGitHubGateway) UpsertControlCenterIssue(ctx context.Context, installationID int64, owner, repo string, existingIssueNum int, title, body string) (int, error) {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return 0, err
	}
	if existingIssueNum > 0 {
		iss, resp, eErr := gh.Issues.Edit(ctx, owner, repo, existingIssueNum, &github.IssueRequest{
			Title: github.Ptr(title),
			Body:  github.Ptr(body),
		})
		g.recordRate(installationID, resp)
		if eErr == nil && iss != nil {
			return iss.GetNumber(), nil
		}
	}
	iss, resp, cErr := gh.Issues.Create(ctx, owner, repo, &github.IssueRequest{
		Title: github.Ptr(title),
		Body:  github.Ptr(body),
	})
	g.recordRate(installationID, resp)
	if cErr != nil || iss == nil {
		return 0, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.UpsertControlCenterIssue", "failed creating Control Center issue", cErr)
	}
	return iss.GetNumber(), nil
}

func (g *LiveGitHubGateway) CreatePRComment(ctx context.Context, installationID int64, owner, repo string, prNumber int, body string) error {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return err
	}
	_, resp, cErr := gh.Issues.CreateComment(ctx, owner, repo, prNumber, &github.IssueComment{Body: github.Ptr(body)})
	g.recordRate(installationID, resp)
	if cErr != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.CreatePRComment", "failed commenting on pull request", cErr)
	}
	return nil
}

func (g *LiveGitHubGateway) ListPullRequestFiles(ctx context.Context, installationID int64, owner, repo string, prNumber int) ([]string, error) {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return nil, err
	}
	files, resp, lErr := gh.PullRequests.ListFiles(ctx, owner, repo, prNumber, &github.ListOptions{PerPage: 100})
	g.recordRate(installationID, resp)
	if lErr != nil {
		return nil, apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.ListPullRequestFiles", "failed listing pull request files", lErr)
	}
	var out []string
	for _, f := range files {
		if f != nil && f.GetFilename() != "" {
			out = append(out, f.GetFilename())
		}
	}
	return out, nil
}

func (g *LiveGitHubGateway) FetchFileAtRef(ctx context.Context, installationID int64, owner, repo, path, ref string) ([]byte, error) {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return nil, err
	}
	raw, _, fErr := fetchRawRepoFile(ctx, gh, owner, repo, path, ref)
	return raw, fErr
}

func (g *LiveGitHubGateway) DeleteCacheEntry(ctx context.Context, installationID int64, owner, repo string, cacheID int64) error {
	gh, _, err := g.clientFor(installationID)
	if err != nil {
		return err
	}
	resp, dErr := gh.Actions.DeleteCachesByID(ctx, owner, repo, cacheID)
	g.recordRate(installationID, resp)
	if dErr != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.DeleteCacheEntry", "failed deleting stale cache entry", dErr)
	}
	return nil
}

func (g *LiveGitHubGateway) execGraphQL(ctx context.Context, hc *http.Client, query string, variables map[string]any, out any) error {
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": variables,
	})
	if err != nil {
		return apperr.Wrap(apperr.CodeInternal, "ghapp.execGraphQL", "failed marshaling graphql request", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.snapshotConfig().GraphQLURL, io.NopCloser(bytes.NewReader(payload)))
	if err != nil {
		return apperr.Wrap(apperr.CodeInternal, "ghapp.execGraphQL", "failed creating graphql request", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.execGraphQL", "graphql request failed", err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 400 {
		return apperr.New(apperr.CodeUpstreamGitHub, "ghapp.execGraphQL", fmt.Sprintf("graphql HTTP %d: %s", resp.StatusCode, string(rawResp)))
	}
	if err := json.Unmarshal(rawResp, out); err != nil {
		return apperr.Wrap(apperr.CodeUpstreamGitHub, "ghapp.execGraphQL", "failed decoding graphql response", err)
	}
	return nil
}

type tokenTransport struct {
	base  http.RoundTripper
	token string
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := t.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	if strings.TrimSpace(t.token) == "" {
		return rt.RoundTrip(req)
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set("Authorization", "Bearer "+strings.TrimSpace(t.token))
	return rt.RoundTrip(cloned)
}
