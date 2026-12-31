package investigation

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
)

const workflow = "name: CI\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n      - run: go test ./...\n"

func fixture() Input {
	return Input{Repo: domain.Repository{ID: 1}, Files: []domain.WorkflowFile{{Path: ".github/workflows/ci.yml", GitHubWorkflowID: 1, RawYAML: []byte(workflow)}}}
}
func TestFailureRequiresSameCommit(t *testing.T) {
	in := fixture()
	now := time.Now()
	in.Runs = []domain.WorkflowRun{{ID: 1, WorkflowID: 1, WorkflowPath: in.Files[0].Path, HeadSHA: "a"}, {ID: 2, WorkflowID: 1, WorkflowPath: in.Files[0].Path, HeadSHA: "b"}}
	in.Jobs = []domain.WorkflowJob{{RunID: 1, Name: "test", Conclusion: "failure", CompletedAt: now, Steps: []domain.JobStep{{Name: "test", Conclusion: "failure"}}}, {RunID: 2, Name: "test", Conclusion: "success", CompletedAt: now.Add(time.Minute), Steps: []domain.JobStep{{Name: "test", Conclusion: "success"}}}}
	r, e := Build(context.Background(), in)
	if e != nil || len(r.Failures) != 1 || r.Failures[0].SuspectedFlaky {
		t.Fatalf("different commit: %+v %v", r.Failures, e)
	}
	in.Runs[1].HeadSHA = "a"
	r, e = Build(context.Background(), in)
	if e != nil || r.Failures[0].SuspectedFlaky {
		t.Fatalf("different run: %+v %v", r.Failures, e)
	}
	in.Runs[1].IsForkPR = true
	r, _ = Build(context.Background(), in)
	if r.Failures[0].SuspectedFlaky {
		t.Fatal("fork evidence used")
	}
}
func TestAIProposedTimeoutAndInvalidReference(t *testing.T) {
	calls := 0
	bad := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls%2 == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"inspect_job","arguments":"{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\"}"}}]}}]}`)
			return
		}
		job := "test"
		if bad {
			job = "other"
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"{\"notes\":[{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"%s\",\"step\":0,\"title\":\"Set timeout\",\"reason\":\"Allow room for observed runs\",\"check\":\"Run CI\",\"edit\":{\"kind\":\"timeout\",\"value\":30}}]}"}}]}`, job)
	}))
	defer server.Close()
	in := fixture()
	in.AI = true
	in.Client = assist.Client{APIKey: "test", BaseURL: server.URL, HTTP: server.Client()}
	for i := int64(1); i <= 3; i++ {
		in.Runs = append(in.Runs, domain.WorkflowRun{ID: i, WorkflowID: 1, WorkflowPath: in.Files[0].Path})
		in.Jobs = append(in.Jobs, domain.WorkflowJob{RunID: i, Name: "test", Conclusion: "success", DurationSeconds: 300})
	}
	r, e := Build(context.Background(), in)
	if e != nil || len(r.Notes) != 1 || r.Notes[0].Patch == nil || !strings.Contains(r.Notes[0].Diff, "timeout-minutes: 30") {
		t.Fatalf("report=%+v err=%v", r, e)
	}
	bad = true
	r, e = Build(context.Background(), in)
	if e != nil || len(r.Notes) != 0 {
		t.Fatalf("uninspected reference accepted: %+v %v", r, e)
	}
}
func TestEmpty(t *testing.T) {
	r, e := Build(context.Background(), Input{})
	if e != nil || r.Workflows == nil || r.Failures == nil || r.Notes == nil {
		t.Fatalf("%+v %v", r, e)
	}
}

func TestSameRunAttemptsAreDistinct(t *testing.T) {
	in := fixture()
	now := time.Now()
	in.Runs = []domain.WorkflowRun{{ID: 1, RunAttempt: 1, WorkflowID: 1, HeadSHA: "same"}, {ID: 1, RunAttempt: 2, WorkflowID: 1, HeadSHA: "same"}}
	in.Jobs = []domain.WorkflowJob{{RunID: 1, RunAttempt: 1, Name: "test", Conclusion: "failure", CompletedAt: now, Steps: []domain.JobStep{{Name: "test", Conclusion: "failure"}}}, {RunID: 1, RunAttempt: 2, Name: "test", Conclusion: "success", CompletedAt: now.Add(time.Minute), Steps: []domain.JobStep{{Name: "test", Conclusion: "success"}}}}
	r, e := Build(context.Background(), in)
	if e != nil || len(r.Failures) != 1 || !r.Failures[0].SuspectedFlaky {
		t.Fatalf("%+v %v", r, e)
	}
}

func TestSafeNumericDiffOmitsShellContextAndOtherEdits(t *testing.T) {
	in := "--- a/.github/workflows/ci.yml\n+++ b/.github/workflows/ci.yml\n@@ -1,3 +1,4 @@\n jobs:\n   test:\n+    timeout-minutes: 30\n     run: echo my-private-value\n"
	got := SafeNumericDiff(".github/workflows/ci.yml", in)
	if strings.Contains(got, "private") || !strings.Contains(got, "+    timeout-minutes: 30") || !strings.Contains(got, "@@ -2,0 +3,1 @@") {
		t.Fatalf("unsafe or incorrect diff: %q", got)
	}
	if SafeNumericDiff(".github/workflows/ci.yml", got) != got {
		t.Fatalf("diff was not stable on repeated sanitization: %s", got)
	}
	if SafeNumericDiff(".github/workflows/ci.yml", strings.Replace(in, "+    timeout-minutes: 30", "+    run: echo secret", 1)) != "" {
		t.Fatal("arbitrary changed line leaked")
	}
}
func TestFailureSourceLineIsNotWorkflowLineAndPassedRetryNotFailure(t *testing.T) {
	in := fixture()
	now := time.Now()
	in.Runs = []domain.WorkflowRun{{ID: 1, RunAttempt: 1, WorkflowID: 1, WorkflowPath: in.Files[0].Path, HeadSHA: "a"}, {ID: 1, RunAttempt: 2, WorkflowID: 1, WorkflowPath: in.Files[0].Path, HeadSHA: "a"}}
	in.Jobs = []domain.WorkflowJob{{RunID: 1, RunAttempt: 1, Name: "test", Conclusion: "failure", CompletedAt: now, Signals: []domain.LogSignals{{Category: "test_failure", Line: 42}}, Steps: []domain.JobStep{{Name: "test", Conclusion: "failure"}}}, {RunID: 1, RunAttempt: 2, Name: "test", Conclusion: "success", CompletedAt: now.Add(time.Minute), Steps: []domain.JobStep{{Name: "test", Conclusion: "success"}}}}
	got, err := Build(context.Background(), in)
	if err != nil || len(got.Failures) != 1 || got.Failures[0].Line != 0 || got.Failures[0].SourceLine != 42 || !got.Failures[0].SuspectedFlaky {
		t.Fatalf("failures: %+v %v", got.Failures, err)
	}
}

func TestFailedRetryWithPassingStepIsNotFlaky(t *testing.T) {
	in := fixture()
	now := time.Now()
	in.Runs = []domain.WorkflowRun{{ID: 1, RunAttempt: 1, WorkflowID: 1, HeadSHA: "same"}, {ID: 1, RunAttempt: 2, WorkflowID: 1, HeadSHA: "same"}}
	in.Jobs = []domain.WorkflowJob{{RunID: 1, RunAttempt: 1, Name: "test", Conclusion: "failure", CompletedAt: now, Steps: []domain.JobStep{{Name: "test", Conclusion: "failure"}}}, {RunID: 1, RunAttempt: 2, Name: "test", Conclusion: "failure", CompletedAt: now.Add(time.Minute), Steps: []domain.JobStep{{Name: "test", Conclusion: "success"}, {Name: "build", Conclusion: "failure"}}}}
	result, err := Build(context.Background(), in)
	if err != nil || len(result.Failures) != 2 || result.Failures[0].SuspectedFlaky {
		t.Fatalf("failed retry classified flaky: %+v %v", result.Failures, err)
	}
}
