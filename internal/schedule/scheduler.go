package schedule

import (
	"context"
	"errors"
	"time"
)

type DueTask struct {
	ID         string
	Kind       TaskKind
	Version    uint64
	NextRunAt  time.Time
	AppEnabled bool
}

type DueClaim struct {
	TaskID          string
	ObservedVersion uint64
	ObservedSlot    time.Time
	Now             time.Time
}

type ClaimedRun struct {
	ID, TaskID, AppID, ChatGroupID, OwnerOpenID, ClaimToken string
	TaskVersion                                             uint64
	Kind                                                    TaskKind
	Silent                                                  bool
	ScheduledFor                                            time.Time
	Payload                                                 string
	Binding                                                 Binding
}

type DueStore interface {
	ListDue(context.Context, time.Time, int) ([]DueTask, error)
	ClaimDue(context.Context, DueClaim) (ClaimedRun, error)
	Skip(context.Context, DueTask, time.Time, string) error
}

type Scheduler struct {
	Store                    DueStore
	Dispatch                 func(context.Context, ClaimedRun) error
	Now                      func() time.Time
	StartupCutoff            time.Time
	ScanLimit                int
	TickInterval             time.Duration
	MisfireGrace             time.Duration
	MaxPromptDispatchPerTick int
}

func (s Scheduler) Tick(ctx context.Context) error {
	if s.Store == nil || s.Dispatch == nil {
		return errors.New("schedule_dependencies_missing")
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	limit := s.ScanLimit
	if limit <= 0 {
		limit = 100
	}
	due, err := s.Store.ListDue(ctx, now, limit)
	if err != nil {
		return err
	}
	grace := s.MisfireGrace
	if grace <= 0 {
		grace = time.Minute
	}
	maxPrompt := s.MaxPromptDispatchPerTick
	if maxPrompt <= 0 {
		maxPrompt = 20
	}
	prompts := 0
	for _, task := range due {
		if task.ID == "" || task.Version == 0 || task.NextRunAt.IsZero() {
			continue
		}
		if !task.AppEnabled {
			if err := s.Store.Skip(ctx, task, now, SkipAppDisabled); err != nil && !errors.Is(err, ErrClaimConflict) {
				return err
			}
			continue
		}
		if !s.StartupCutoff.IsZero() && task.NextRunAt.Before(s.StartupCutoff) || task.NextRunAt.Before(now.Add(-grace)) {
			if err := s.Store.Skip(ctx, task, now, SkipMissed); err != nil && !errors.Is(err, ErrClaimConflict) {
				return err
			}
			continue
		}
		if task.Kind == TaskPrompt && prompts >= maxPrompt {
			continue
		}
		run, err := s.Store.ClaimDue(ctx, DueClaim{TaskID: task.ID, ObservedVersion: task.Version, ObservedSlot: task.NextRunAt, Now: now})
		if errors.Is(err, ErrClaimConflict) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.Dispatch(ctx, run); err != nil {
			return err
		}
		if task.Kind == TaskPrompt {
			prompts++
		}
	}
	return nil
}

func (s Scheduler) Run(ctx context.Context) error {
	if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
		return err
	}
	interval := s.TickInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				return err
			}
		}
	}
}
