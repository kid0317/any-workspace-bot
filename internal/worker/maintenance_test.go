package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestMaintenanceGateRejectsBeforePersistingAndResumes(t *testing.T) {
	repo := newMemoryRepo()
	m := New(repo, nil, nil, nil, Options{}, nil)
	defer m.cancel()
	m.accepting = 1
	if m.BeginMaintenance() {
		t.Fatal("accepted while an intake is in flight")
	}
	m.accepting = 0
	if !m.BeginMaintenance() {
		t.Fatal("idle manager refused pause")
	}
	a := domain.App{ID: "a", Enabled: true}
	in := domain.Input{ChatID: "g", ChatType: "group", SenderID: "u", MessageID: "m", Kind: "text", Text: "hello"}
	if err := m.Accept(context.Background(), a, in); !errors.Is(err, ErrRestarting) {
		t.Fatal(err)
	}
	if len(repo.inputs) != 0 {
		t.Fatal("paused input was acknowledged/persisted")
	}
	m.ResumeAdmission()
	if !m.beginAdmission() {
		t.Fatal("did not resume")
	}
	m.endAdmission()
}
