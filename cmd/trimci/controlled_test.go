package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/experiment"
)

func TestTrialPinsHarness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	harness := filepath.Join(t.TempDir(), "fixture")
	digest := strings.Repeat("a", 64)
	script := fmt.Sprintf(`#!/bin/sh
test "$1" = context || exit 1
echo '{"endpoint":10,"spend_cents":1,"context_digest":"%[1]s","tests_digest":"%[1]s","outputs_digest":"%[1]s","negative_control_failed":true,"secondary":"passed"}'
`, digest)
	if err := os.WriteFile(harness, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		cmd := newTrialCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(append([]string{"../../testdata/reviewed-schedule.json", harness}, args...))
		err := cmd.Execute()
		return buf.String(), err
	}
	preview, err := run()
	if err != nil {
		t.Fatal(err)
	}
	_, hash, ok := strings.Cut(preview, "--approve ")
	hash = strings.TrimSpace(hash)
	if !ok || len(hash) != 64 {
		t.Fatal(preview)
	}
	raw, err := run("--approve", hash)
	if err != nil {
		t.Fatal(err, raw)
	}
	var r experiment.Record
	if err := decodeOne([]byte(raw), &r); err != nil || len(r.Trial.Pairs) != 6 || r.Trial.Spend == nil || *r.Trial.Spend != 12 {
		t.Fatal(raw)
	}
	if err := os.WriteFile(harness, []byte(script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--approve", hash); err == nil {
		t.Fatal("changed harness accepted")
	}
}

func TestBlindedEvaluation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		if _, err := b.ReadFrom(r.Body); err != nil || strings.Contains(b.String(), "expected\u005c\u0022") {
			t.Error("label leaked or unreadable input")
		}
		probe := "context"
		if strings.Contains(b.String(), `"goal"`) {
			t.Error("unexpected unencoded data")
		}
		if strings.Contains(b.String(), `\"goal\":\"failure\"`) {
			probe = "failure"
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"{\"probe\":\"%s\",\"sample\":1}"}}]}`, probe)
	}))
	defer srv.Close()
	t.Setenv("OPENAI_API_KEY", "fixture")
	t.Setenv("OPENAI_BASE_URL", srv.URL)
	t.Setenv("OPENAI_MODEL", "fixture")
	run := func(args ...string) evaluation {
		cmd := newEvalCmd()
		var b bytes.Buffer
		cmd.SetOut(&b)
		cmd.SetArgs(append([]string{"../../testdata/investigator-example.json"}, args...))
		if err := cmd.Execute(); err != nil {
			t.Fatal(err, b.String())
		}
		var result evaluation
		if err := decodeOne(b.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := run()
	if result.Calls != 0 || result.Baseline != 2 {
		t.Fatal(result)
	}
	live := run("--live", "--approve", result.Digest)
	triple := run("--live", "--approve", result.Digest, "--repeats", "3")
	if triple.Calls != 9 || triple.Correct != 2 || triple.Unstable != 0 || len(triple.Outcomes) != 3 {
		t.Fatal(triple)
	}
	if live.Calls != 3 || live.Correct != 2 {
		t.Fatal(live)
	}
}
