package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func (s *Store) SessionUsage(ctx context.Context, session string) (domain.SessionUsage, error) {
	return ReadSessionUsage(ctx, s.DB, session, s.database.AdoptionManifest != "")
}

func ReadSessionUsage(ctx context.Context, db *sql.DB, session string, legacy ...bool) (domain.SessionUsage, error) {
	var total domain.SessionUsage
	if len(legacy) > 0 && legacy[0] {
		var input, output, cached int64
		err := db.QueryRowContext(ctx, `SELECT u.input_tokens,u.output_tokens,u.cached_input_tokens FROM thread_usage_snapshots u JOIN awb_sessions s ON s.native_id=u.thread_id AND s.app_id=u.app_id JOIN chat_groups g ON g.id=s.channel_id AND g.chat_type=u.chat_type AND g.chat_id=u.chat_id WHERE s.id=?`, session).Scan(&input, &output, &cached)
		if err == nil {
			total.Add(&domain.Usage{InputTokens: &input, OutputTokens: &output, CacheReadTokens: &cached, Source: "legacy_native_thread_snapshot"})
		} else if !errors.Is(err, sql.ErrNoRows) {
			return total, errors.New("legacy_usage_unavailable")
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT usage_json FROM awb_runs WHERE session_id=? ORDER BY created_at,id`, session)
	if err != nil {
		return total, errors.New("session_usage_unavailable")
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			return total, errors.New("session_usage_unavailable")
		}
		var usage *domain.Usage
		if len(raw) > 0 && json.Unmarshal(raw, &usage) != nil {
			return total, errors.New("session_usage_invalid")
		}
		total.Add(usage)
	}
	if rows.Err() != nil {
		return total, errors.New("session_usage_unavailable")
	}
	return total, nil
}
