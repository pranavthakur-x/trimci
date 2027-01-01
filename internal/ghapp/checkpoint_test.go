package ghapp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
)

func TestPageCheckpoint(t *testing.T) {
	total := 101
	a := evidence.Attempt{Key: evidence.Key{Run: 1, Number: 1}, WorkflowID: 2, Status: "completed", Origin: evidence.Same, Created: time.Now().UTC()}
	old := a
	old.Expected = &total
	for i := range 100 {
		old.Jobs = append(old.Jobs, evidence.Job{ID: int64(i + 1)})
	}
	data, _ := json.Marshal(old.Jobs)
	old.Pages = []evidence.Page{{Number: 1, Next: 2, Count: 100, Digest: evidence.Digest(string(data))}}
	c := collection{resume: &old}
	ids := map[int64]bool{}
	if page := c.resumePages(&a, ids); page != 2 || !ids[100] || len(a.Jobs) != 100 {
		t.Fatal("checkpoint rejected", page)
	}
	old.Jobs[0].ID = 99
	if page := c.resumePages(&a, ids); page != 1 {
		t.Fatal("accepted altered page")
	}
}
