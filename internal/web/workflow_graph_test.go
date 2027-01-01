package web

import (
	"strings"
	"testing"
)

func TestInventoryTrace(t *testing.T) {
	file := func(uses string) []byte { return []byte("on: push\njobs:\n  call:\n    uses: " + uses + "\n") }
	a, b, c, d := "a/app/.github/workflows/a.yml", "b/lib/.github/workflows/b.yml", "b/lib/.github/workflows/c.yml", "d/down/.github/workflows/d.yml"
	files := map[string][]byte{a: file(b + "@main"), b: file("./.github/workflows/c.yml"), c: file(b + "@" + strings.Repeat("a", 40)), d: file(a + "@main")}
	g := traceInventory(a, files)
	if g == nil || len(g.Edges) != 4 || g.Partial {
		t.Fatal(g)
	}
	delete(files, b)
	g = traceInventory(a, files)
	if !g.Partial || len(g.Edges) != 1 || g.Edges[0].Caller != d {
		t.Fatal(g)
	}
}
