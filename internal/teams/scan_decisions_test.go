package teams

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestDecisionLastCredit(t *testing.T) {
	ctx := t.Context()
	t.Setenv("TRIMCI_INITIAL_CREDITS", "1")
	svc := New(nil)
	w, err := svc.Create(ctx, Identity{ID: 1, Login: "owner"}, "Team")
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	var wg sync.WaitGroup
	winners := make(chan string, 16)
	for i := range 16 {
		wg.Go(func() {
			key := fmt.Sprintf("case-%d", i)
			prior, err := svc.StartDecision(ctx, w.ID, 1, key, expires)
			if err == nil && prior.Status == "" {
				winners <- key
			} else if !errors.Is(err, ErrInsufficientCredits) {
				t.Errorf("start: %v", err)
			}
		})
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatal("expected one hold", len(winners))
	}
	key := <-winners
	if err := svc.Debit(ctx, w.ID, 1, "other"); !errors.Is(err, ErrInsufficientCredits) {
		t.Fatal("spent held funds", err)
	}
	if err := svc.FinishDecision(ctx, w.ID, 1, key, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartDecision(ctx, w.ID, 1, "retry", expires); err != nil {
		t.Fatal(err)
	}
	if err := svc.FinishDecision(ctx, w.ID, 1, "retry", "steps/1"); err != nil {
		t.Fatal(err)
	}
	if prior, err := svc.StartDecision(ctx, w.ID, 1, "retry", expires); err != nil || prior.Status != "completed" {
		t.Fatal("last-credit replay", err)
	}
	if balance, err := svc.Balance(ctx, w.ID); err != nil || balance != 0 {
		t.Fatal(balance, err)
	}
}
