package logparser

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
)

// Hard defensive resource limits to guarantee zero-OOM and defeat decompression bombs.
const (
	MaxSingleLogStreamBytes   = 10 * 1024 * 1024 // 10 MiB per job stream
	MaxCompressedZipBytes     = 15 * 1024 * 1024 // 15 MiB compressed archive
	MaxTotalUncompressedBytes = 25 * 1024 * 1024 // 25 MiB cumulative across all entries
	MaxZipEntries             = 256              // max files inside one run ZIP
	MaxScannerLineBytes       = 256 * 1024       // 256 KiB single line buffer
)

var (
	ansiEscapeRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

	reExactHit      = regexp.MustCompile(`Cache hit occurred on the primary key ([^,]+), not saving cache`)
	reRestoreHit    = regexp.MustCompile(`Cache restored from key:\s*(.+)`)
	reCacheMiss     = regexp.MustCompile(`Cache not found for input keys:\s*(.+)`)
	reCacheSizeMB   = regexp.MustCompile(`Cache Size:\s*~?(\d+)\s*MB`)
	reCacheLimitErr = regexp.MustCompile(`(?i)(Cache service responded with 400|Quota exceeded|Cache is read-only|Unable to reserve cache with key.*limit)`)
	reDockerHit     = regexp.MustCompile(`importing cache manifest from gha`)
	reGoFailure     = regexp.MustCompile(`--- FAIL: (Test[A-Za-z0-9_]+(?:/[A-Za-z0-9_.-]+)*)`)
	rePyFailure     = regexp.MustCompile(`(?:^|\s)FAILED ([A-Za-z0-9_./-]+\.py::[A-Za-z0-9_:.\[\]-]+)`)
	reSourceLine    = regexp.MustCompile(`(?:[A-Za-z0-9_./-]+\.(?:go|py)):(\d{1,7}):`)
	reProbeFooter   = regexp.MustCompile(`TRIMCI_METRICS=(\{[^\r\n]+\})`)
)

// LogContext supplies repository/job metadata attached to extracted cache events.
type LogContext struct {
	RepoID     int64
	WorkflowID int64
	JobID      int64
	JobName    string
	StepName   string
}

// ParseResult contains structured signals extracted in-memory from a job or run log stream.
// Raw log text is never retained.
type ParseResult struct {
	Signals           []domain.LogSignals
	CacheEvents       []domain.CacheEvent
	Probe             *domain.ProbeMetrics
	ColdInstallSawRun bool
	DockerCacheHit    bool
}

// ParseRawLogStream extracts cache hit/miss events and optional Tier-2 probe metrics from a raw job log stream.
func ParseRawLogStream(ctx context.Context, r io.Reader, meta LogContext) (res ParseResult, err error) {
	ctx, span := obs.StartSpan(ctx, "logparser.ParseRawLogStream",
		slog.Int64("job_id", meta.JobID),
		slog.String("job_name", meta.JobName),
	)
	defer span.End(&err)

	if r == nil {
		return ParseResult{}, apperr.New(apperr.CodeInvalidInput, "logparser.ParseRawLogStream", "nil log reader")
	}

	// Read up to MaxSingleLogStreamBytes + 1 so we detect truncation deterministically without OOM.
	limited := &countingLimitReader{r: r, max: MaxSingleLogStreamBytes}
	scanner := bufio.NewScanner(limited)
	buf := make([]byte, 32*1024)
	scanner.Buffer(buf, MaxScannerLineBytes)

	currentStep := meta.StepName
	if currentStep == "" {
		currentStep = "job-log"
	}
	var pendingSizeMB int

	for scanner.Scan() {
		line := sanitizeLogLine(scanner.Text())
		if line == "" {
			continue
		}

		// Track GitHub Actions group headings ("##[group]Run actions/cache@v4") for step attribution.
		if strings.Contains(line, "##[group]") {
			if idx := strings.Index(line, "##[group]"); idx >= 0 {
				grp := strings.TrimSpace(line[idx+len("##[group]"):])
				if grp != "" {
					currentStep = grp
				}
			}
			continue
		}

		// Capture only restricted test identifiers and numeric source positions, never log text.
		if len(res.Signals) < 20 {
			category := ""
			lower := strings.ToLower(line)
			if strings.Contains(lower, "operation timed out") || strings.Contains(lower, "job has exceeded the maximum execution time") {
				category = "timeout"
			} else if strings.Contains(lower, "could not resolve host") || strings.Contains(lower, "temporary failure in name resolution") {
				category = "network"
			}
			if category != "" {
				found := false
				for _, sig := range res.Signals {
					if sig.Category == category {
						found = true
					}
				}
				if !found {
					res.Signals = append(res.Signals, domain.LogSignals{Category: category})
				}
			}
		}
		if len(res.Signals) < 20 {
			test := ""
			if m := reGoFailure.FindStringSubmatch(line); len(m) == 2 {
				test = m[1]
			}
			if m := rePyFailure.FindStringSubmatch(line); len(m) == 2 {
				test = m[1]
			}
			if test != "" && len(test) <= 180 && guard.ScrubSecretsAndPII(test) == test {
				duplicate := false
				for _, v := range res.Signals {
					if v.Test == test {
						duplicate = true
					}
				}
				if !duplicate {
					res.Signals = append(res.Signals, domain.LogSignals{Category: "test_failure", Test: test})
				}
			}
			if m := reSourceLine.FindStringSubmatch(line); len(m) == 2 && len(res.Signals) > 0 && res.Signals[len(res.Signals)-1].Line == 0 {
				res.Signals[len(res.Signals)-1].Line, _ = strconv.Atoi(m[1])
			}
		}
		// Fast-path prefilter: skip regex engine completely on the 99.9% of log lines without target tokens!
		hasCacheWord := strings.Contains(line, "Cache") || strings.Contains(line, "cache") || strings.Contains(line, "Quota")
		if hasCacheWord {
			if m := reCacheSizeMB.FindStringSubmatch(line); len(m) == 2 {
				if sz, convErr := strconv.Atoi(m[1]); convErr == nil && sz >= 0 {
					pendingSizeMB = sz
				}
			}

			if m := reExactHit.FindStringSubmatch(line); len(m) == 2 {
				res.Signals = recordCacheHit(res.Signals)
				res.CacheEvents = append(res.CacheEvents, newCacheEvent(meta, currentStep, domain.CacheExactHit, m[1], pendingSizeMB))
				pendingSizeMB = 0
				continue
			}

			if m := reRestoreHit.FindStringSubmatch(line); len(m) == 2 {
				res.Signals = recordCacheHit(res.Signals)
				keyPrefix := sanitizeKeyPrefix(m[1])
				res.CacheEvents = appendOrDedupeRestore(res.CacheEvents, newCacheEvent(meta, currentStep, domain.CacheRestoreHit, keyPrefix, pendingSizeMB))
				pendingSizeMB = 0
				continue
			}

			if m := reCacheMiss.FindStringSubmatch(line); len(m) == 2 {
				res.CacheEvents = append(res.CacheEvents, newCacheEvent(meta, currentStep, domain.CacheMiss, m[1], 0))
				continue
			}

			if reCacheLimitErr.MatchString(line) {
				res.CacheEvents = append(res.CacheEvents, newCacheEvent(meta, currentStep, domain.CacheSaveFailedLimit, "quota-exceeded", 0))
				continue
			}

			if strings.Contains(line, "gha") && reDockerHit.MatchString(line) {
				res.DockerCacheHit = true
			}
		}

		if !res.ColdInstallSawRun && isColdPackageDownloadLine(line) {
			res.ColdInstallSawRun = true
		}

		if strings.Contains(line, "TRIMCI_METRICS=") {
			if m := reProbeFooter.FindStringSubmatch(line); len(m) == 2 {
				if probe, ok := parseAndValidateProbeJSON(m[1]); ok {
					res.Probe = probe
				}
			}
		}
	}

	if scanErr := scanner.Err(); scanErr != nil {
		if limited.exceeded || errors.Is(scanErr, bufio.ErrTooLong) {
			return res, apperr.Wrap(apperr.CodeStreamLimitExceeded, "logparser.ParseRawLogStream", "log stream or line exceeded safety cap", scanErr)
		}
		return res, apperr.Wrap(apperr.CodeInternal, "logparser.ParseRawLogStream", "failed scanning log stream", scanErr)
	}
	if limited.exceeded {
		return res, apperr.New(apperr.CodeStreamLimitExceeded, "logparser.ParseRawLogStream", "log stream exceeded 10 MiB safety cap")
	}

	span.AddAttr(slog.Int("cache_events", len(res.CacheEvents)))
	return res, nil
}

// ParseZipArchive safely inspects a GitHub Actions workflow run ZIP archive in memory,
// defeating ZIP bombs AND preventing double-counting between root `<job>.txt` and `<job>/<step>.txt` entries.
func ParseZipArchive(ctx context.Context, zipBytes []byte, baseMeta LogContext) (res ParseResult, err error) {
	ctx, span := obs.StartSpan(ctx, "logparser.ParseZipArchive", slog.Int("zip_bytes", len(zipBytes)))
	defer span.End(&err)

	if len(zipBytes) == 0 {
		return ParseResult{}, apperr.New(apperr.CodeInvalidInput, "logparser.ParseZipArchive", "empty zip archive")
	}
	if len(zipBytes) > MaxCompressedZipBytes {
		return ParseResult{}, apperr.New(apperr.CodeStreamLimitExceeded, "logparser.ParseZipArchive", "compressed zip exceeds 15 MiB limit")
	}

	zr, openErr := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if openErr != nil {
		return ParseResult{}, apperr.Wrap(apperr.CodeInvalidInput, "logparser.ParseZipArchive", "corrupt zip archive", openErr)
	}
	if len(zr.File) > MaxZipEntries {
		return ParseResult{}, apperr.New(apperr.CodeStreamLimitExceeded, "logparser.ParseZipArchive", "zip entry count exceeds 256 safety limit")
	}

	// Detect if GitHub included per-step subdirectory logs (`<job>/<step_num>_<step>.txt`).
	// If subdirectories exist, skip top-level combined `<num>_<job>.txt` files to prevent 2x duplicate events!
	hasStepSubdirs := false
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() && strings.Contains(f.Name, "/") && strings.HasSuffix(f.Name, ".txt") {
			hasStepSubdirs = true
			break
		}
	}

	var totalRead int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !strings.HasSuffix(f.Name, ".txt") {
			continue
		}
		if hasStepSubdirs && !strings.Contains(f.Name, "/") {
			continue
		}

		remainingBudget := int64(MaxTotalUncompressedBytes) - totalRead
		if remainingBudget <= 0 {
			return res, apperr.New(apperr.CodeStreamLimitExceeded, "logparser.ParseZipArchive", "zip decompressed size exceeded 25 MiB bomb guard")
		}

		rc, fErr := f.Open()
		if fErr != nil {
			return res, apperr.Wrap(apperr.CodeInvalidInput, "logparser.ParseZipArchive", "failed opening zip entry", fErr)
		}

		entryMeta := baseMeta
		jobName, stepName := parseGitHubZipEntryPath(f.Name)
		if entryMeta.JobName == "" {
			entryMeta.JobName = jobName
		}
		if stepName != "" {
			entryMeta.StepName = stepName
		}

		entryLimit := remainingBudget
		if entryLimit > MaxSingleLogStreamBytes {
			entryLimit = MaxSingleLogStreamBytes
		}
		counted := &byteCounterReader{r: io.LimitReader(rc, entryLimit+1)}
		subRes, parseErr := ParseRawLogStream(ctx, counted, entryMeta)
		_ = rc.Close()

		totalRead += counted.n
		if totalRead > MaxTotalUncompressedBytes {
			return res, apperr.New(apperr.CodeStreamLimitExceeded, "logparser.ParseZipArchive", "zip decompressed size exceeded 25 MiB bomb guard")
		}
		if parseErr != nil {
			return res, parseErr
		}

		res.CacheEvents = append(res.CacheEvents, subRes.CacheEvents...)
		for _, signal := range subRes.Signals {
			if len(res.Signals) >= 20 {
				break
			}
			duplicate := false
			for _, existing := range res.Signals {
				if existing == signal {
					duplicate = true
					break
				}
			}
			if !duplicate {
				res.Signals = append(res.Signals, signal)
			}
		}
		if subRes.Probe != nil {
			res.Probe = subRes.Probe
		}
		if subRes.ColdInstallSawRun {
			res.ColdInstallSawRun = true
		}
		if subRes.DockerCacheHit {
			res.DockerCacheHit = true
		}
	}

	return res, nil
}

func newCacheEvent(meta LogContext, step string, outcome domain.CacheOutcome, rawKey string, sizeMB int) domain.CacheEvent {
	if outcome == domain.CacheExactHit {
		// Upgrade any earlier restore_hit for the same step if caller uses appendOrDedupeRestore.
	}
	return domain.CacheEvent{
		RepoID:           meta.RepoID,
		WorkflowID:       meta.WorkflowID,
		JobID:            meta.JobID,
		JobName:          meta.JobName,
		StepName:         step,
		Outcome:          outcome,
		PrimaryKeyPrefix: sanitizeKeyPrefix(rawKey),
		CacheSizeMB:      sizeMB,
		ObservedAt:       time.Now().UTC(),
	}
}

func appendOrDedupeRestore(events []domain.CacheEvent, candidate domain.CacheEvent) []domain.CacheEvent {
	for _, existing := range events {
		if existing.StepName == candidate.StepName && existing.PrimaryKeyPrefix == candidate.PrimaryKeyPrefix {
			return events
		}
	}
	return append(events, candidate)
}

func sanitizeLogLine(line string) string {
	line = strings.TrimRight(line, "\r\n")
	// Strip leading ISO8601 GitHub Actions runner timestamp ("2026-12-30T04:01:02.1234567Z ").
	if len(line) > 29 && line[4] == '-' && line[7] == '-' && line[10] == 'T' {
		if sp := strings.IndexByte(line, ' '); sp > 19 && sp <= 35 {
			line = line[sp+1:]
		}
	}
	if strings.ContainsRune(line, '\x1b') {
		line = ansiEscapeRE.ReplaceAllString(line, "")
	}
	return strings.TrimSpace(line)
}

func sanitizeKeyPrefix(raw string) string {
	first := strings.Split(raw, ",")[0]
	first = strings.Trim(first, " \"'")
	first = guard.ScrubSecretsAndPII(first)
	if len(first) > 48 {
		return first[:48] + "..."
	}
	return first
}

func parseGitHubZipEntryPath(name string) (jobName, stepName string) {
	parts := strings.Split(name, "/")
	if len(parts) >= 2 {
		jobName = parts[0]
		base := strings.TrimSuffix(parts[len(parts)-1], ".txt")
		if idx := strings.IndexByte(base, '_'); idx >= 0 && idx+1 < len(base) {
			stepName = base[idx+1:]
		} else {
			stepName = base
		}
		return jobName, stepName
	}
	base := strings.TrimSuffix(parts[0], ".txt")
	if idx := strings.IndexByte(base, '_'); idx >= 0 && idx+1 < len(base) {
		return base[idx+1:], ""
	}
	return base, ""
}

func isColdPackageDownloadLine(line string) bool {
	return strings.Contains(line, "added ") && strings.Contains(line, " packages in ") ||
		strings.Contains(line, "Downloading ") && strings.Contains(line, ".whl") ||
		strings.Contains(line, "Downloading crates ...") ||
		strings.Contains(line, "go: downloading ")
}

func parseAndValidateProbeJSON(raw string) (*domain.ProbeMetrics, bool) {
	if len(raw) > 2048 {
		return nil, false
	}
	var pm domain.ProbeMetrics
	if err := json.Unmarshal([]byte(raw), &pm); err != nil {
		return nil, false
	}
	if pm.PeakCPUPct < 0 || pm.PeakCPUPct > 100 || pm.P95CPUPct < 0 || pm.P95CPUPct > 100 {
		return nil, false
	}
	if pm.PeakRAMMB < 0 || pm.TotalRAMMB <= 0 || pm.PeakRAMMB > 2*1024*1024 {
		return nil, false
	}
	return &pm, true
}

type countingLimitReader struct {
	r        io.Reader
	max      int64
	read     int64
	exceeded bool
}

func (c *countingLimitReader) Read(p []byte) (int, error) {
	if c.read > c.max {
		c.exceeded = true
		return 0, io.EOF
	}
	rem := (c.max + 1) - c.read
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read > c.max {
		c.exceeded = true
		return n, io.EOF
	}
	return n, err
}

type byteCounterReader struct {
	r io.Reader
	n int64
}

func (b *byteCounterReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	return n, err
}

func recordCacheHit(signals []domain.LogSignals) []domain.LogSignals {
	for _, s := range signals {
		if s.CacheHit {
			return signals
		}
	}
	if len(signals) < 20 {
		return append(signals, domain.LogSignals{Category: "cache", CacheHit: true})
	}
	return signals
}
