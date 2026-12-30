package patcher

import (
	"fmt"
	"strings"

	"github.com/trimci/trimci/internal/apperr"
)

// DiffStats summarizes line-level unified diff metrics for diff-hygiene enforcement.
type DiffStats struct {
	AddedLines          int
	RemovedLines        int
	DeletedCommentLines int
	Hunks               int
}

// BuildUnifiedDiff computes a compact git-style unified diff with 3 lines of context
// using Myers/LCS line matching, alongside DiffStats for comment-preservation checks.
func BuildUnifiedDiff(path string, beforeBytes, afterBytes []byte) (string, DiffStats) {
	beforeLines := splitNormalizedLines(string(beforeBytes))
	afterLines := splitNormalizedLines(string(afterBytes))

	ops := computeLineEdits(beforeLines, afterLines)

	var stats DiffStats
	for _, op := range ops {
		switch op.kind {
		case editInsert:
			stats.AddedLines++
		case editDelete:
			stats.RemovedLines++
			if isYAMLCommentLine(op.text) {
				if !hasMatchingCommentInInsertions(ops, op.text) {
					stats.DeletedCommentLines++
				}
			}
		}
	}

	if stats.AddedLines == 0 && stats.RemovedLines == 0 {
		return "", stats
	}

	const ctxWindow = 3
	changedIdx := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind != editEqual {
			for k := max(0, i-ctxWindow); k <= min(len(ops)-1, i+ctxWindow); k++ {
				changedIdx[k] = true
			}
		}
	}

	var b strings.Builder
	b.WriteString("--- a/" + path + "\n")
	b.WriteString("+++ b/" + path + "\n")

	i := 0
	for i < len(ops) {
		if !changedIdx[i] {
			i++
			continue
		}
		start := i
		for i < len(ops) && changedIdx[i] {
			i++
		}
		end := i
		stats.Hunks++

		oldStart, oldCount := hunkRange(ops, start, end, true)
		newStart, newCount := hunkRange(ops, start, end, false)
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for k := start; k < end; k++ {
			switch ops[k].kind {
			case editEqual:
				b.WriteString(" " + ops[k].text + "\n")
			case editDelete:
				b.WriteString("-" + ops[k].text + "\n")
			case editInsert:
				b.WriteString("+" + ops[k].text + "\n")
			}
		}
	}

	return b.String(), stats
}

// VerifyDiffHygiene guarantees that a patch actually changed target lines, did not delete any developer
// comments, and stayed surgical (<= 4 hunks).
func VerifyDiffHygiene(stats DiffStats) error {
	const op = "patcher.VerifyDiffHygiene"
	if stats.AddedLines == 0 && stats.RemovedLines == 0 {
		return apperr.New(apperr.CodeDiffHygieneViolation, op, "generated patch produced zero changes")
	}
	if stats.DeletedCommentLines > 0 {
		return apperr.New(apperr.CodeDiffHygieneViolation, op, "patch deleted existing YAML comment lines").
			WithMeta("deleted_comments", stats.DeletedCommentLines)
	}
	if stats.Hunks > 4 {
		return apperr.New(apperr.CodeDiffHygieneViolation, op, "patch touched too many unrelated hunks").
			WithMeta("hunks", stats.Hunks)
	}
	return nil
}

type editKind uint8

const (
	editEqual editKind = iota
	editDelete
	editInsert
)

type lineEdit struct {
	kind    editKind
	text    string
	oldLine int // 1-based
	newLine int // 1-based
}

func splitNormalizedLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

const maxLCSMatrixCells = 2_000_000 // hard OOM cap (~16 MB worst-case) after prefix/suffix stripping

func computeLineEdits(a, b []string) []lineEdit {
	// Fast-path O(1)-memory common prefix & common suffix trim!
	// On a 50,000-line YAML file with a 5-line surgical edit, this shrinks the LCS matrix from 2.5B cells (20 GB!) to ~25 cells (<1 KB)!
	prefixLen := 0
	for prefixLen < len(a) && prefixLen < len(b) && a[prefixLen] == b[prefixLen] {
		prefixLen++
	}
	suffixLen := 0
	for (prefixLen+suffixLen) < len(a) &&
		(prefixLen+suffixLen) < len(b) &&
		a[len(a)-1-suffixLen] == b[len(b)-1-suffixLen] {
		suffixLen++
	}

	var ops []lineEdit
	for k := 0; k < prefixLen; k++ {
		ops = append(ops, lineEdit{kind: editEqual, text: a[k], oldLine: k + 1, newLine: k + 1})
	}

	midA := a[prefixLen : len(a)-suffixLen]
	midB := b[prefixLen : len(b)-suffixLen]
	n, m := len(midA), len(midB)

	if n*m > maxLCSMatrixCells {
		// Adversarial giant full-file replacement fallback: linear delete + insert without quadratic RAM allocation.
		for i := 0; i < n; i++ {
			ops = append(ops, lineEdit{kind: editDelete, text: midA[i], oldLine: prefixLen + i + 1, newLine: prefixLen + 1})
		}
		for j := 0; j < m; j++ {
			ops = append(ops, lineEdit{kind: editInsert, text: midB[j], oldLine: prefixLen + n + 1, newLine: prefixLen + j + 1})
		}
	} else if n > 0 || m > 0 {
		dp := make([][]int, n+1)
		for i := range dp {
			dp[i] = make([]int, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if midA[i] == midB[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}

		i, j := 0, 0
		for i < n && j < m {
			if midA[i] == midB[j] {
				ops = append(ops, lineEdit{kind: editEqual, text: midA[i], oldLine: prefixLen + i + 1, newLine: prefixLen + j + 1})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, lineEdit{kind: editDelete, text: midA[i], oldLine: prefixLen + i + 1, newLine: prefixLen + j + 1})
				i++
			} else {
				ops = append(ops, lineEdit{kind: editInsert, text: midB[j], oldLine: prefixLen + i + 1, newLine: prefixLen + j + 1})
				j++
			}
		}
		for i < n {
			ops = append(ops, lineEdit{kind: editDelete, text: midA[i], oldLine: prefixLen + i + 1, newLine: prefixLen + j + 1})
			i++
		}
		for j < m {
			ops = append(ops, lineEdit{kind: editInsert, text: midB[j], oldLine: prefixLen + i + 1, newLine: prefixLen + j + 1})
			j++
		}
	}

	oldSuffixBase := len(a) - suffixLen
	newSuffixBase := len(b) - suffixLen
	for k := 0; k < suffixLen; k++ {
		ops = append(ops, lineEdit{
			kind:    editEqual,
			text:    a[oldSuffixBase+k],
			oldLine: oldSuffixBase + k + 1,
			newLine: newSuffixBase + k + 1,
		})
	}
	return ops
}

func hunkRange(ops []lineEdit, start, end int, isOld bool) (startLine int, count int) {
	for k := start; k < end; k++ {
		if isOld && (ops[k].kind == editEqual || ops[k].kind == editDelete) {
			if startLine == 0 {
				startLine = ops[k].oldLine
			}
			count++
		}
		if !isOld && (ops[k].kind == editEqual || ops[k].kind == editInsert) {
			if startLine == 0 {
				startLine = ops[k].newLine
			}
			count++
		}
	}
	if startLine == 0 && start < len(ops) {
		if isOld {
			startLine = ops[start].oldLine
		} else {
			startLine = ops[start].newLine
		}
	}
	return startLine, count
}

func isYAMLCommentLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "#")
}

func hasMatchingCommentInInsertions(ops []lineEdit, deletedLine string) bool {
	targetComment := extractTrailingComment(deletedLine)
	if targetComment == "" {
		return false
	}
	for _, op := range ops {
		if op.kind == editInsert && strings.Contains(op.text, targetComment) {
			return true
		}
	}
	return false
}

func extractTrailingComment(line string) string {
	idx := findYAMLCommentIndex(line)
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(line[idx:])
}

// findYAMLCommentIndex implements YAML 1.2 quote-aware comment scanning:
// `#` starts a comment ONLY when outside `'...'` and `"..."` quotes AND at column 0 or preceded by space/tab!
func findYAMLCommentIndex(line string) int {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inSingle {
			if ch == '\'' {
				// YAML escapes single quote as '' inside single-quoted scalars
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '\\' {
				i++
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return i
			}
		}
	}
	return -1
}
