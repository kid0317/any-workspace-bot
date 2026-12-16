package worker

import (
	"testing"
	"time"
)

func TestExpiredRunIsRecordedAsTimeoutRatherThanUserCancel(t *testing.T) {
	engine := &fakeEngine{gate: make(chan struct{})}
	m, repo, a, _ := setup(t, engine, &fakeClient{}, Options{RunTimeout: 20 * time.Millisecond})
	a.WorkspaceMode = "work"
	accept(t, m, a, input("timeout", "wait", "u", "c"))
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		runs := repo.doneRuns()
		if len(runs) == 1 {
			if runs[0].State != "failed" || runs[0].ErrorCode != "run_timeout" {
				t.Fatal(runs[0])
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run timeout did not finish")
}
