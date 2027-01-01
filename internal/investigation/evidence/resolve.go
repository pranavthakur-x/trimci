package evidence

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

// Definition contains only parsed timing facts. Commit identifies the exact
// workflow source, while Blob lets identical definitions share a cohort.
type Definition struct {
	Commit, Blob string
	Families     []Family
}
type Family struct {
	ID     string
	Needs  []string
	Names  []string
	Matrix bool
}
type variant map[string]string

var variable = regexp.MustCompile(`\$\{\{\s*matrix\.([a-zA-Z0-9_-]+)\s*\}\}`)
var jobID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,99}$`)

func literal(v actionlint.RawYAMLValue) (string, bool) {
	s, ok := v.(*actionlint.RawYAMLString)
	if !ok || s.Value == "" || len(s.Value) > 256 || strings.Contains(s.Value, "${{") {
		return "", false
	}
	return s.Value, true
}
func combinations(cs *actionlint.MatrixCombinations) ([]variant, bool) {
	if cs == nil {
		return nil, true
	}
	if cs.ContainsExpression() || len(cs.Combinations) > 256 {
		return nil, false
	}
	out := make([]variant, 0, len(cs.Combinations))
	for _, c := range cs.Combinations {
		v := variant{}
		for k, a := range c.Assigns {
			value, ok := literal(a.Value)
			if !ok {
				return nil, false
			}
			v[k] = value
		}
		if len(v) == 0 || len(v) > 32 {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func expand(m *actionlint.Matrix) ([]variant, []string) {
	if m.Expression != nil || len(m.Rows) > 32 {
		return nil, nil
	}
	// Expression rows have no Name or source position in actionlint's AST.
	for _, row := range m.Rows {
		if row == nil || row.Expression != nil || row.Name == nil || row.Name.Pos == nil {
			return nil, nil
		}
	}
	keys := slices.Sorted(maps.Keys(m.Rows))
	// GitHub's default display suffix follows declaration order.
	slices.SortStableFunc(keys, func(a, b string) int {
		x, y := m.Rows[a].Name.Pos, m.Rows[b].Name.Pos
		return cmp.Or(cmp.Compare(x.Line, y.Line), cmp.Compare(x.Col, y.Col))
	})
	base := []variant{{}}
	if len(keys) == 0 {
		base = nil
	}
	for _, key := range keys {
		row := m.Rows[key]
		if len(row.Values) == 0 || len(row.Values)*len(base) > 256 {
			return nil, nil
		}
		var next []variant
		for _, v := range base {
			for _, raw := range row.Values {
				value, ok := literal(raw)
				if !ok {
					return nil, nil
				}
				leg := maps.Clone(v)
				leg[key] = value
				next = append(next, leg)
			}
		}
		base = next
	}
	excludes, ok := combinations(m.Exclude)
	if !ok {
		return nil, nil
	}
	base = slices.DeleteFunc(base, func(v variant) bool {
		for _, ex := range excludes {
			if matches(v, ex) {
				return true
			}
		}
		return false
	})
	includes, ok := combinations(m.Include)
	if !ok {
		return nil, nil
	}
	// Each include matches the original axes. Added fields may be overwritten,
	// and an appended leg is never a base for a subsequent include.
	original := len(base)
	for _, inc := range includes {
		matched := false
		for _, leg := range base[:original] {
			compatible := true
			for key, val := range inc {
				if m.Rows[key] != nil && leg[key] != val {
					compatible = false
					break
				}
			}
			if compatible {
				maps.Copy(leg, inc)
				matched = true
			}
		}
		if !matched {
			base = append(base, inc)
		}
		if len(base) > 256 {
			return nil, nil
		}
	}
	return base, keys
}
func matches(v, subset variant) bool {
	for key, val := range subset {
		if v[key] != val {
			return false
		}
	}
	return true
}

func names(j *actionlint.Job) []string {
	if j.WorkflowCall != nil {
		return nil
	}
	name := j.ID.Value
	if j.Name != nil {
		name = j.Name.Value
	}
	if len(name) > 512 {
		return nil
	}
	if j.Strategy == nil || j.Strategy.Matrix == nil {
		if strings.Contains(name, "${{") {
			return nil
		}
		return []string{Digest(name)}
	}
	legs, keys := expand(j.Strategy.Matrix)
	var out []string
	for _, v := range legs {
		display := name
		if variable.MatchString(name) {
			display = variable.ReplaceAllStringFunc(name, func(token string) string {
				key := strings.ToLower(variable.FindStringSubmatch(token)[1])
				if value, ok := v[key]; ok {
					return value
				}
				return token
			})
		} else if len(keys) > 0 && len(keys) == len(v) {
			var values []string
			for _, k := range keys {
				if v[k] == "" {
					return nil
				}
				values = append(values, v[k])
			}
			display += " (" + strings.Join(values, ", ") + ")"
		} else {
			return nil
		}
		if strings.Contains(display, "${{") || len(display) > 1024 {
			return nil
		}
		out = append(out, Digest(display))
	}
	return out
}

func ParseDefinition(ctx context.Context, raw []byte, commit, blob string) (def *Definition, err error) {
	_, span := obs.StartSpan(ctx, "evidence.ParseDefinition")
	defer span.End(&err)
	if len(raw) == 0 || len(raw) > MaxSourceBytes || commit == "" || blob == "" {
		return nil, apperr.New(apperr.CodeInvalidInput, "evidence.ParseDefinition", "missing or oversized workflow revision")
	}
	wf, issues := actionlint.Parse(raw)
	if wf == nil || len(issues) != 0 || len(wf.Jobs) == 0 || len(wf.Jobs) > 256 {
		return nil, apperr.New(apperr.CodeValidationFailed, "evidence.ParseDefinition", "unsupported workflow syntax or size")
	}
	def = &Definition{Commit: commit, Blob: blob}
	count := 0
	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]
		if !jobID.MatchString(j.ID.Value) {
			return nil, apperr.New(apperr.CodeValidationFailed, "evidence.ParseDefinition", "invalid job identifier")
		}
		f := Family{ID: j.ID.Value, Names: names(j), Matrix: j.Strategy != nil && j.Strategy.Matrix != nil}
		count += len(f.Names)
		if count > 1024 {
			return nil, apperr.New(apperr.CodeValidationFailed, "evidence.ParseDefinition", "too many workflow variants")
		}
		for _, need := range j.Needs {
			f.Needs = append(f.Needs, need.Value)
		}
		def.Families = append(def.Families, f)
	}
	return def, nil
}

func resolve(a *accounted) {
	expected := 0
	byName := map[string][]int{}
	for i, f := range a.Definition.Families {
		if len(f.Names) == 0 {
			a.valid = false
		}
		expected += len(f.Names)
		for _, name := range f.Names {
			byName[name] = append(byName[name], i)
		}
	}
	seen := map[string]int{}
	for _, j := range a.rows {
		seen[j.NameKey]++
	}
	for i := range a.rows {
		j := &a.rows[i]
		indexes := byName[j.NameKey]
		if len(indexes) == 0 || len(indexes) != seen[j.NameKey] {
			a.valid = false
			continue
		}
		f := a.Definition.Families[indexes[0]]
		if len(indexes) > 1 {
			a.valid = false
			if slices.ContainsFunc(indexes, func(k int) bool { return k != indexes[0] }) {
				continue
			}
		}
		j.role = f.ID
		j.matrix = f.Matrix
	}
	if len(a.rows) != expected {
		a.valid = false
	}
}
