// Package conversation owns the persisted interactive session binding.
package conversation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type Repository interface {
	ActiveSession(context.Context, string) (*domain.Session, error)
	CreateSession(context.Context, domain.Session) error
	CreateDetachedSession(context.Context, domain.Session) error
	ArchiveSession(context.Context, string, string) error
	ArchiveDetachedSession(context.Context, string) error
	PreviousTurn(context.Context, string) (*domain.Turn, error)
}

// NewDetached creates a persisted engine session that is intentionally not
// installed as the channel's interactive active_session_id.
func (s *Service) NewDetached(ctx context.Context, app domain.App, channelID string) (domain.Session, error) {
	workspace, err := enginegateway.CanonicalWorkspace(app.WorkspaceDir)
	if err != nil {
		return domain.Session{}, err
	}
	profile := app.Profile
	if profile.Engine == "" {
		profile = enginegateway.MockProfile()
	}
	id, err := newID()
	if err != nil {
		return domain.Session{}, err
	}
	created, err := s.engine.Open(ctx, newSession(id, app.ID, channelID, workspace, profile))
	if err != nil {
		return domain.Session{}, err
	}
	if err := s.repo.CreateDetachedSession(ctx, created); err != nil {
		_ = s.engine.CloseSession(ctx, created)
		return domain.Session{}, errors.New("session_create_failed")
	}
	return created, nil
}

func (s *Service) FinishDetached(ctx context.Context, session domain.Session) error {
	if session.ID == "" || session.ChannelID == "" {
		return errors.New("session_configuration_mismatch")
	}
	if err := s.engine.CloseSession(ctx, session); err != nil {
		return err
	}
	if err := s.repo.ArchiveDetachedSession(ctx, session.ID); err != nil {
		return errors.New("session_archive_failed")
	}
	return nil
}

func newSession(id, appID, channelID, workspace string, profile domain.Profile) domain.Session {
	stateDir := ""
	if profile.Engine != "mock" {
		stateDir = profile.StateDirectory()
		if profile.Engine != "codex" {
			stateDir = filepath.Join(stateDir, appID, id)
		}
	}
	return domain.Session{ID: id, AppID: appID, ChannelID: channelID, WorkspaceDir: workspace, Engine: profile.Engine, Profile: profile, State: "active", StateStoreRef: stateDir}
}

type Service struct {
	repo   Repository
	engine enginegateway.Engine
}

func New(repo Repository, engine enginegateway.Engine) *Service {
	return &Service{repo: repo, engine: engine}
}

func newID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", errors.New("session_id_unavailable")
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	value := hex.EncodeToString(bytes[:])
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:], nil
}

func (s *Service) Ensure(ctx context.Context, app domain.App, channelID string) (domain.Session, *domain.Turn, error) {
	workspace, err := enginegateway.CanonicalWorkspace(app.WorkspaceDir)
	if err != nil {
		return domain.Session{}, nil, err
	}
	active, err := s.repo.ActiveSession(ctx, channelID)
	if err != nil {
		return domain.Session{}, nil, errors.New("session_lookup_failed")
	}
	profile := app.Profile
	if profile.Engine == "" {
		profile = enginegateway.MockProfile()
	}
	if active != nil {
		if active.AppID != app.ID || active.ChannelID != channelID {
			return domain.Session{}, nil, errors.New("session_configuration_mismatch")
		}
		if active.WorkspaceDir != workspace || active.Profile != profile {
			if err := s.Reset(ctx, channelID); err != nil {
				return domain.Session{}, nil, err
			}
			active = nil
		}
	}
	if active != nil {
		if active.State != "active" || active.NativeID == "" {
			return domain.Session{}, nil, errors.New("session_opening_incomplete")
		}
		resumed, err := s.engine.Resume(ctx, *active)
		if err != nil {
			return domain.Session{}, nil, err
		}
		if resumed.NativeID != active.NativeID {
			return domain.Session{}, nil, errors.New("native_session_mismatch")
		}
		if profile.Engine != "mock" {
			return resumed, nil, nil
		}
		previous, err := s.repo.PreviousTurn(ctx, active.ID)
		if err != nil {
			return domain.Session{}, nil, errors.New("session_history_failed")
		}
		return resumed, previous, nil
	}
	id, err := newID()
	if err != nil {
		return domain.Session{}, nil, err
	}
	created, err := s.engine.Open(ctx, newSession(id, app.ID, channelID, workspace, profile))
	if err != nil {
		return domain.Session{}, nil, err
	}
	if err := s.repo.CreateSession(ctx, created); err != nil {
		_ = s.engine.CloseSession(ctx, created)
		return domain.Session{}, nil, errors.New("session_create_failed")
	}
	return created, nil, nil
}

func (s *Service) Reset(ctx context.Context, channelID string) error {
	active, err := s.repo.ActiveSession(ctx, channelID)
	if err != nil {
		return errors.New("session_lookup_failed")
	}
	if active == nil {
		return nil
	}
	if active.ChannelID != channelID {
		return errors.New("session_configuration_mismatch")
	}
	if err := s.engine.CloseSession(ctx, *active); err != nil {
		return err
	}
	if err := s.repo.ArchiveSession(ctx, channelID, active.ID); err != nil {
		return errors.New("session_archive_failed")
	}
	return nil
}
