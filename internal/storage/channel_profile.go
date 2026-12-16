package storage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// A channel ID is accepted only within its real App and group scope.
func (s *Store) ChannelProfile(ctx context.Context, app, channel string) (domain.ChannelProfile, error) {
	v := domain.ChannelProfile{}
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `SELECT app_id,id,agent_profile_json,profile_version FROM chat_groups WHERE app_id=? AND id=? AND chat_type='group'`, app, channel).Scan(&v.AppID, &v.ChannelID, &raw, &v.Version)
	if err != nil {
		return v, errors.New("group_channel_not_found")
	}
	if len(raw) > 0 && json.Unmarshal(raw, &v.Override) != nil {
		return v, errors.New("group_profile_invalid")
	}
	return v, nil
}
func (s *Store) SetChannelProfile(ctx context.Context, old domain.ChannelProfile, want *domain.ChannelAgentProfile) error {
	var raw any
	if want != nil {
		b, e := json.Marshal(want)
		if e != nil {
			return e
		}
		raw = b
	}
	r, e := s.DB.ExecContext(ctx, `UPDATE chat_groups SET agent_profile_json=?,profile_version=profile_version+1 WHERE app_id=? AND id=? AND chat_type='group' AND profile_version=?`, raw, old.AppID, old.ChannelID, old.Version)
	if e != nil {
		return errors.New("group_profile_write_failed")
	}
	n, e := r.RowsAffected()
	if e != nil || n != 1 {
		return errors.New("group_profile_changed_retry")
	}
	return nil
}
func (s *Store) ChannelProfiles(ctx context.Context) ([]domain.ChannelProfile, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT app_id,id,agent_profile_json,profile_version FROM chat_groups WHERE agent_profile_json IS NOT NULL`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var all []domain.ChannelProfile
	for rows.Next() {
		var v domain.ChannelProfile
		var raw []byte
		if e = rows.Scan(&v.AppID, &v.ChannelID, &raw, &v.Version); e != nil {
			return nil, e
		}
		if json.Unmarshal(raw, &v.Override) != nil {
			return nil, errors.New("group_profile_invalid")
		}
		all = append(all, v)
	}
	return all, rows.Err()
}
