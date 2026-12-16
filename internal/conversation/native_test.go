package conversation

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"testing"
)

type nativeStub struct {
	enginegateway.Engine
	opens, resumes, closes int
}

func (n *nativeStub) Open(_ context.Context, s domain.Session) (domain.Session, error) {
	n.opens++
	s.State = "opening"
	return s, nil
}
func (n *nativeStub) Resume(_ context.Context, s domain.Session) (domain.Session, error) {
	n.resumes++
	return s, nil
}
func (n *nativeStub) CloseSession(context.Context, domain.Session) error { n.closes++; return nil }

func TestNativeOpeningIsBoundAndRequiresExplicitNewAfterFailure(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRepository{}
	engine := &nativeStub{}
	a := domain.App{ID: "app", WorkspaceDir: t.TempDir(), Profile: domain.Profile{ID: "claude@v1", Engine: "claude", StateRoot: t.TempDir()}}
	first, prev, err := New(repo, engine).Ensure(ctx, a, "channel")
	if err != nil || first.Engine != "claude" || first.State != "opening" || first.NativeID != "" || prev != nil {
		t.Fatalf("open: %+v %v", first, err)
	}
	if _, _, err = New(repo, engine).Ensure(ctx, a, "channel"); err == nil || engine.opens != 1 || engine.resumes != 0 {
		t.Fatal("incomplete native opening must remain bound, not be recreated")
	}
	if err = New(repo, engine).Reset(ctx, "channel"); err != nil || !repo.archived || engine.closes != 1 {
		t.Fatal("opening without native ID must be resettable")
	}
}

func TestProfileChangeArchivesOldBindingWithoutReusingNativeContext(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	repo := &memoryRepository{active: &domain.Session{ID: "old", AppID: "app", ChannelID: "ch", WorkspaceDir: dir, Engine: "mock", Profile: enginegateway.MockProfile(), NativeID: "mock:old", State: "active"}}
	engine := &nativeStub{}
	a := domain.App{ID: "app", WorkspaceDir: dir, Profile: domain.Profile{ID: "claude@v2", Engine: "claude", StateRoot: t.TempDir()}}
	next, _, err := New(repo, engine).Ensure(ctx, a, "ch")
	if err != nil || !repo.archived || next.ID == "old" || engine.closes != 1 || engine.resumes != 0 {
		t.Fatalf("profile switch reused context: %+v %v", next, err)
	}
}
