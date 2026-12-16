package schedule

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeDueStore struct {
	due     []DueTask
	claimed []string
	skipped map[string]string
}

func (f *fakeDueStore) ListDue(context.Context, time.Time, int) ([]DueTask, error) {
	return append([]DueTask(nil), f.due...), nil
}
func (f *fakeDueStore) ClaimDue(_ context.Context, claim DueClaim) (ClaimedRun, error) {
	f.claimed = append(f.claimed, claim.TaskID)
	return ClaimedRun{ID: "run-" + claim.TaskID, TaskID: claim.TaskID}, nil
}
func (f *fakeDueStore) Skip(_ context.Context, task DueTask, _ time.Time, reason string) error {
	if f.skipped == nil {
		f.skipped = map[string]string{}
	}
	f.skipped[task.ID] = reason
	return nil
}

func TestSchedulerSkipsStartupMisfiresAndDisabledAppsWithoutDispatch(t *testing.T) {
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	store := &fakeDueStore{due: []DueTask{
		{ID: "startup", Version: 1, NextRunAt: now.Add(-time.Minute), AppEnabled: true},
		{ID: "disabled", Version: 1, NextRunAt: now, AppEnabled: false},
		{ID: "current", Version: 1, NextRunAt: now, AppEnabled: true},
	}}
	var dispatched []string
	s := Scheduler{Store: store, Now: func() time.Time { return now }, StartupCutoff: now.Add(-30 * time.Second), Dispatch: func(_ context.Context, run ClaimedRun) error {
		dispatched = append(dispatched, run.TaskID)
		return nil
	}}
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(dispatched) != 1 || dispatched[0] != "current" || len(store.claimed) != 1 {
		t.Fatalf("dispatch=%v claims=%v", dispatched, store.claimed)
	}
	if store.skipped["startup"] != SkipMissed || store.skipped["disabled"] != SkipAppDisabled {
		t.Fatalf("skipped=%v", store.skipped)
	}
}

func TestSchedulerUsesConfiguredGraceAndPromptBudget(t *testing.T) {
	now := time.Now().UTC()
	store := &fakeDueStore{due: []DueTask{
		{ID: "one", Kind: TaskPrompt, Version: 1, NextRunAt: now.Add(-90 * time.Second), AppEnabled: true},
		{ID: "two", Kind: TaskPrompt, Version: 1, NextRunAt: now, AppEnabled: true},
		{ID: "script", Kind: TaskScript, Version: 1, NextRunAt: now, AppEnabled: true},
	}}
	s := Scheduler{Store: store, Now: func() time.Time { return now }, MisfireGrace: 2 * time.Minute, MaxPromptDispatchPerTick: 1, Dispatch: func(context.Context, ClaimedRun) error { return nil }}
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(store.claimed, ",") != "one,script" || len(store.skipped) != 0 {
		t.Fatal(store.claimed, store.skipped)
	}
}
