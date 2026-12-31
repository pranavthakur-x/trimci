package astutil

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/rhysd/actionlint"
	"mvdan.cc/sh/v3/syntax"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

var (
	ghaExprPlaceholderRE = regexp.MustCompile(`\$\{\{.*?\}\}`)
	untrustedInputExprRE = regexp.MustCompile(`(?i)\$\{\{[^}]*?\bgithub\.(?:head_ref|event\.(?:issue\.title|issue\.body|pull_request\.title|pull_request\.body|pull_request\.head\.ref|head_commit\.message|comment\.body|review\.body|commits\[[^\]]+\]\.message))`)
)

// ShellCommand represents a parsed command invocation extracted from a `run:` block via mvdan.cc/sh/v3/syntax.
type ShellCommand struct {
	Name string
	Args []string
	Line int
}

// SecurityFinding represents a workflow security hazard checked for pre/post non-regression.
type SecurityFinding struct {
	Rule   string
	JobID  string
	Line   int
	Detail string
}

// ParsedWorkflow bundles actionlint's typed GitHub Actions AST, goccy/go-yaml's comment-preserving AST,
// and mvdan/sh parsed shell commands for every job step.
type ParsedWorkflow struct {
	Path                string
	Raw                 []byte
	Workflow            *actionlint.Workflow
	SyntaxErrors        []*actionlint.Error
	LintErrors          []*actionlint.Error
	YAMLFile            *ast.File
	JobShellCommands    map[string][][]ShellCommand // jobID (lowercase) -> stepIdx -> commands
	HasAnchorsOrAliases bool
}

// ParseWorkflow parses raw YAML bytes into actionlint AST, goccy/go-yaml comment AST, and mvdan/sh shell ASTs.
func ParseWorkflow(ctx context.Context, path string, raw []byte) (pw *ParsedWorkflow, err error) {
	ctx, span := obs.StartSpan(ctx, "astutil.ParseWorkflow",
		slog.String("path", path),
		slog.Int("bytes", len(raw)),
	)
	defer span.End(&err)

	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, apperr.New(apperr.CodeInvalidInput, "astutil.ParseWorkflow", "empty workflow YAML")
	}
	if len(raw) > 2*1024*1024 {
		return nil, apperr.New(apperr.CodeStreamLimitExceeded, "astutil.ParseWorkflow", "workflow YAML exceeds 2 MiB safety cap")
	}

	yamlFile, yErr := parser.ParseBytes(raw, parser.ParseComments)
	if yErr != nil {
		return nil, apperr.Wrap(apperr.CodeValidationFailed, "astutil.ParseWorkflow", "invalid YAML syntax", yErr)
	}

	wf, parseErrs := actionlint.Parse(raw)
	if wf == nil {
		msg := "failed parsing GitHub Actions workflow schema"
		if len(parseErrs) > 0 {
			msg = parseErrs[0].Error()
		}
		return nil, apperr.New(apperr.CodeValidationFailed, "astutil.ParseWorkflow", msg)
	}

	linter, lInitErr := actionlint.NewLinter(io.Discard, &actionlint.LinterOptions{
		// Recognize GitHub's official larger x64/ARM64 hosted runner labels priced by TrimCI.
		IgnorePatterns: []string{
			`label "ubuntu-24\.04-arm-(4|8|16|32|64)-cores" is unknown`,
			`label "ubuntu-latest-(32|64)-cores" is unknown`,
		},
	})
	var lintErrs []*actionlint.Error
	if lInitErr == nil {
		lintErrs, _ = linter.Lint(path, raw, nil)
	}

	pw = &ParsedWorkflow{
		Path:                path,
		Raw:                 append([]byte(nil), raw...),
		Workflow:            wf,
		SyntaxErrors:        parseErrs,
		LintErrors:          lintErrs,
		YAMLFile:            yamlFile,
		HasAnchorsOrAliases: detectAnchorsOrAliases(yamlFile),
	}

	pw.parseShellSteps()
	span.AddAttr(slog.Int("jobs", len(wf.Jobs)), slog.Int("lint_errors", len(lintErrs)))
	return pw, nil
}

// ParseSignals reads typed jobs and shell operations for static overviews.
// Skip the full patch linter and comment AST when there is no edit to verify.
func ParseSignals(path string, raw []byte) *ParsedWorkflow {
	if len(raw) == 0 || len(raw) > 2<<20 {
		return nil
	}
	wf, errs := actionlint.Parse(raw)
	if wf == nil || len(errs) != 0 || len(wf.Jobs) == 0 {
		return nil
	}
	pw := &ParsedWorkflow{Path: path, Workflow: wf}
	pw.parseShellSteps()
	return pw
}

func (pw *ParsedWorkflow) parseShellSteps() {
	wf := pw.Workflow
	pw.JobShellCommands = make(map[string][][]ShellCommand, len(wf.Jobs))
	for jobID, job := range wf.Jobs {
		if job == nil {
			continue
		}
		stepCmds := make([][]ShellCommand, len(job.Steps))
		for idx, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			execRun, ok := step.Exec.(*actionlint.ExecRun)
			if !ok || execRun.Run == nil {
				continue
			}
			shellName := ""
			if execRun.Shell != nil {
				shellName = strings.ToLower(strings.TrimSpace(execRun.Shell.Value))
			}
			if isPosixShell(shellName) {
				stepCmds[idx] = ParseShellCommands(execRun.Run.Value)
			}
		}
		pw.JobShellCommands[jobID] = stepCmds
	}

}

func isPosixShell(shell string) bool {
	switch shell {
	case "", "bash", "sh":
		return true
	default:
		return false
	}
}

// ParseShellCommands parses a Bash/POSIX script into concrete command calls using mvdan.cc/sh/v3/syntax.
// GitHub Actions `${{ ... }}` template expressions are replaced with a safe identifier token first
// so valid workflow expressions never trigger spurious shell parse errors, and bash comments are ignored.
func ParseShellCommands(script string) []ShellCommand {
	sanitized := ghaExprPlaceholderRE.ReplaceAllString(script, "__GHA_EXPR__")
	p := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := p.Parse(strings.NewReader(sanitized), "run.sh")
	if err != nil || file == nil {
		return nil
	}

	printer := syntax.NewPrinter()
	var cmds []ShellCommand
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		var parts []string
		for _, word := range call.Args {
			var buf bytes.Buffer
			_ = printer.Print(&buf, word)
			parts = append(parts, strings.TrimSpace(buf.String()))
		}
		if len(parts) > 0 && parts[0] != "" {
			cmds = append(cmds, ShellCommand{
				Name: parts[0],
				Args: parts[1:],
				Line: int(call.Pos().Line()),
			})
		}
		return true
	})
	return cmds
}

func detectAnchorsOrAliases(f *ast.File) bool {
	if f == nil {
		return false
	}
	found := false
	for _, doc := range f.Docs {
		if doc == nil || doc.Body == nil {
			continue
		}
		ast.Walk(&anchorVisitor{onFound: func() { found = true }}, doc.Body)
		if found {
			return true
		}
	}
	return found
}

type anchorVisitor struct {
	onFound func()
}

func (v *anchorVisitor) Visit(n ast.Node) ast.Visitor {
	if n == nil {
		return nil
	}
	switch n.(type) {
	case *ast.AnchorNode, *ast.AliasNode, *ast.MergeKeyNode:
		v.onFound()
		return nil
	}
	return v
}

// HasEvent checks whether the workflow triggers on eventName (e.g. "pull_request", "push", "merge_group").
func (pw *ParsedWorkflow) HasEvent(eventName string) bool {
	return pw.FindWebhookEvent(eventName) != nil || pw.hasOtherEvent(eventName)
}

func (pw *ParsedWorkflow) hasOtherEvent(eventName string) bool {
	if pw == nil || pw.Workflow == nil {
		return false
	}
	for _, ev := range pw.Workflow.On {
		if ev != nil && strings.EqualFold(ev.EventName(), eventName) {
			return true
		}
	}
	return false
}

// FindWebhookEvent locates a *actionlint.WebhookEvent by name (e.g. "push", "pull_request", "pull_request_target").
func (pw *ParsedWorkflow) FindWebhookEvent(eventName string) *actionlint.WebhookEvent {
	if pw == nil || pw.Workflow == nil {
		return nil
	}
	for _, ev := range pw.Workflow.On {
		wh, ok := ev.(*actionlint.WebhookEvent)
		if ok && wh != nil && strings.EqualFold(wh.EventName(), eventName) {
			return wh
		}
	}
	return nil
}

// ScanSecurityFindings audits a ParsedWorkflow for critical GitHub Actions security anti-patterns
// (mirroring zizmor's pull_request_target pwn-request, template injection, and write-all rules).
func ScanSecurityFindings(pw *ParsedWorkflow) []SecurityFinding {
	if pw == nil || pw.Workflow == nil {
		return nil
	}
	var out []SecurityFinding
	hasPRT := pw.HasEvent("pull_request_target")

	if pw.Workflow.Permissions != nil && pw.Workflow.Permissions.All != nil &&
		strings.EqualFold(pw.Workflow.Permissions.All.Value, "write-all") {
		out = append(out, SecurityFinding{
			Rule:   "SEC_WRITE_ALL_PERMISSIONS",
			Detail: "workflow-level permissions: write-all",
		})
	}

	for jobID, job := range pw.Workflow.Jobs {
		if job == nil {
			continue
		}
		if PermissionLevel(job.Permissions) == "write-all" {
			out = append(out, SecurityFinding{Rule: "SEC_WRITE_ALL_PERMISSIONS", JobID: jobID, Detail: "job-level permissions: write-all"})
		}
		for _, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			line := 0
			if step.Pos != nil {
				line = step.Pos.Line
			}
			switch ex := step.Exec.(type) {
			case *actionlint.ExecAction:
				if hasPRT && ex.Uses != nil && strings.HasPrefix(strings.ToLower(ex.Uses.Value), "actions/checkout@") {
					if refIn, ok := ex.Inputs["ref"]; ok && refIn != nil && refIn.Value != nil {
						valLower := strings.ToLower(refIn.Value.Value)
						if strings.Contains(valLower, "pull_request.head") || strings.Contains(valLower, "github.head_ref") {
							out = append(out, SecurityFinding{
								Rule: "SEC_PRT_UNTRUSTED_CHECKOUT", Line: line,
								JobID:  jobID,
								Detail: "checkout of untrusted PR head inside pull_request_target",
							})
						}
					}
				}
			case *actionlint.ExecRun:
				if ex.Run != nil && untrustedInputExprRE.MatchString(ex.Run.Value) {
					out = append(out, SecurityFinding{
						Rule: "SEC_TEMPLATE_INJECTION", Line: line,
						JobID:  jobID,
						Detail: "untrusted github.event/head_ref expression interpolated directly in run script",
					})
				}
			}
		}
	}
	return out
}

// VerifyNoSecurityRegression returns CodeSecurityRegression if `after` introduces any security finding
// not already present in `before`.
func VerifyNoSecurityRegression(before, after *ParsedWorkflow) error {
	beforeSet := make(map[string]struct{})
	for _, f := range ScanSecurityFindings(before) {
		beforeSet[f.Rule+"|"+f.JobID] = struct{}{}
	}
	for _, f := range ScanSecurityFindings(after) {
		key := f.Rule + "|" + f.JobID
		if _, existed := beforeSet[key]; !existed {
			return apperr.New(apperr.CodeSecurityRegression, "astutil.VerifyNoSecurityRegression",
				"patch introduced new workflow security risk: "+f.Rule+" ("+f.Detail+")")
		}
	}
	return nil
}
