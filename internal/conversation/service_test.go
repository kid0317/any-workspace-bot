package conversation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type memoryRepository struct {
	active   *domain.Session
	detached map[string]domain.Session
	previous *domain.Turn
	archived bool
}

func (m *memoryRepository) ActiveSession(context.Context, string) (*domain.Session, error) {
	if m.active == nil {
		return nil, nil
	}
	copy := *m.active
	return &copy, nil
}
func (m *memoryRepository) CreateSession(_ context.Context, s domain.Session) error {
	m.active = &s
	return nil
}
func (m *memoryRepository) CreateDetachedSession(_ context.Context, s domain.Session) error {
	if m.detached == nil {
		m.detached = make(map[string]domain.Session)
	}
	m.detached[s.ID] = s
	return nil
}
func (m *memoryRepository) ArchiveDetachedSession(_ context.Context, id string) error {
	s, ok := m.detached[id]
	if !ok {
		return errors.New("missing detached session")
	}
	s.State = "archived"
	m.detached[id] = s
	return nil
}
func (m *memoryRepository) ArchiveSession(context.Context, string, string) error {
	m.active = nil
	m.archived = true
	return nil
}
func (m *memoryRepository) PreviousTurn(context.Context, string) (*domain.Turn, error) {
	return m.previous, nil
}

func TestPersistentBindingAndPreviousTurnSurviveServiceRecreation(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRepository{}
	app := domain.App{ID: "app", WorkspaceDir: t.TempDir(), Model: "original-model"}
	gateway := enginegateway.New(enginegateway.NewMock(time.Millisecond))
	first, previous, err := New(repo, gateway).Ensure(ctx, app, "channel")
	if err != nil || previous != nil || first.NativeID != "mock:"+first.ID || first.Profile != enginegateway.MockProfile() {
		t.Fatalf("create: %#v %#v %v", first, previous, err)
	}
	repo.previous = &domain.Turn{User: "preserved marker", Assistant: "previous answer"}
	second, previous, err := New(repo, gateway).Ensure(ctx, app, "channel")
	if err != nil || second.ID != first.ID || second.NativeID != first.NativeID || previous.User != "preserved marker" {
		t.Fatalf("resume: %#v %#v %v", second, previous, err)
	}
	if app.Model != "original-model" {
		t.Fatal("rewrote app model")
	}
	service := New(repo, gateway)
	if err := service.Reset(ctx, "channel"); err != nil {
		t.Fatal(err)
	}
	if !repo.archived || repo.active != nil {
		t.Fatal("new did not archive binding")
	}
	repo.previous = nil
	third, previous, err := service.Ensure(ctx, app, "channel")
	if err != nil || third.ID == first.ID || previous != nil {
		t.Fatalf("new did not start clean: %#v %#v %v", third, previous, err)
	}
}

type closeFailure struct{ enginegateway.Engine }

func (closeFailure) CloseSession(context.Context, domain.Session) error {
	return errors.New("close_failed")
}

func TestResetFailureAndWrongAppKeepOriginalBinding(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRepository{}
	app := domain.App{ID: "app", WorkspaceDir: t.TempDir()}
	gateway := enginegateway.New(enginegateway.NewMock(time.Millisecond))
	first, _, err := New(repo, gateway).Ensure(ctx, app, "channel")
	if err != nil {
		t.Fatal(err)
	}
	if err := New(repo, closeFailure{gateway}).Reset(ctx, "channel"); err == nil || repo.active == nil || repo.active.ID != first.ID {
		t.Fatal("close failure lost original binding")
	}
	wrong := app
	wrong.ID = "other-app"
	if _, _, err := New(repo, gateway).Ensure(ctx, wrong, "channel"); err == nil || repo.active.ID != first.ID {
		t.Fatal("cross-app binding accepted or replaced")
	}
	repo.active.NativeID = "mock:missing-session"
	if _, _, err := New(repo, gateway).Ensure(ctx, app, "channel"); err == nil || repo.active.ID != first.ID {
		t.Fatal("resume failure silently created a new session")
	}
}

func TestDetachedSessionNeverReadsOrChangesInteractiveBinding(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRepository{}
	app := domain.App{ID: "app", WorkspaceDir: t.TempDir()}
	gateway := enginegateway.New(enginegateway.NewMock(time.Millisecond))
	service := New(repo, gateway)
	interactive, _, err := service.Ensure(ctx, app, "channel")
	if err != nil {
		t.Fatal(err)
	}
	repo.previous = &domain.Turn{User: "interactive secret", Assistant: "interactive answer"}
	detached, err := service.NewDetached(ctx, app, "channel")
	if err != nil {
		t.Fatal(err)
	}
	if detached.ID == interactive.ID || repo.active == nil || repo.active.ID != interactive.ID {
		t.Fatalf("detached changed active binding: interactive=%s detached=%s active=%#v", interactive.ID, detached.ID, repo.active)
	}
	if _, exists := repo.detached[detached.ID]; !exists {
		t.Fatal("detached session was not persisted")
	}
	if err := service.FinishDetached(ctx, detached); err != nil {
		t.Fatal(err)
	}
	if repo.detached[detached.ID].State != "archived" || repo.active == nil || repo.active.ID != interactive.ID {
		t.Fatal("detached finish changed interactive binding")
	}
}
