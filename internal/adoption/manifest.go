// Package adoption implements the explicit, offline legacy takeover operation.
package adoption

import (
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"time"
)

type Table struct {
	Name               string   `json:"name"`
	Columns            []string `json:"columns"`
	Keys               []string `json:"primary_key"`
	Rows               int64    `json:"rows"`
	Digest             string   `json:"digest"`
	ContinuationDigest string   `json:"continuation_digest"`
	KeysFile           string   `json:"keys_file"`
	MutableChannels    []string `json:"verification_mutable_channels,omitempty"`
}
type Channel struct {
	ID             string         `json:"id"`
	AppID          string         `json:"app_id"`
	ChatID         string         `json:"chat_id"`
	ChatType       string         `json:"chat_type"`
	NativeID       string         `json:"native_id"`
	Catalog        string         `json:"catalog"`
	Alias          string         `json:"alias"`
	Profile        domain.Profile `json:"profile"`
	Workspace      string         `json:"workspace"`
	StateDirectory string         `json:"state_directory"`
	Valid          bool           `json:"old_resume_valid"`
	OldError       string         `json:"old_resume_error,omitempty"`
	SessionID      string         `json:"session_id"`
	UpdatedAt      time.Time      `json:"updated_at"`
}
type VerifyCase struct {
	AppID    string `json:"app_id"`
	ChatID   string `json:"chat_id"`
	SenderID string `json:"sender_id"`
	Input    string `json:"input"`
	Expected string `json:"expected"`
	NativeID string `json:"native_id"`
}
type Resource struct {
	Path   string `json:"path"`
	Backup string `json:"backup"`
	Digest string `json:"digest"`
	Mode   uint32 `json:"mode"`
}
type Manifest struct {
	config.AdoptionHeader
	CreatedAt         time.Time         `json:"created_at"`
	SourceRoot        string            `json:"source_root"`
	SourceConfig      string            `json:"source_config"`
	SourceEnv         string            `json:"source_env"`
	TargetConfig      string            `json:"target_config"`
	TargetEnv         string            `json:"target_env"`
	Tables            []Table           `json:"tables"`
	Channels          []Channel         `json:"channels"`
	Cases             []VerifyCase      `json:"verification_cases"`
	ResourceRoots     []string          `json:"resource_roots"`
	SharedNativeFiles []string          `json:"shared_native_files,omitempty"`
	RuntimeLinks      map[string]string `json:"runtime_links,omitempty"`
	Resources         []Resource        `json:"resources"`
	SQLBackup         string            `json:"sql_backup"`
	SQLDigest         string            `json:"sql_digest"`
}

func Read(path string) (Manifest, error) {
	var m Manifest
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &m) != nil || m.MigrationID == "" || m.Database == "" {
		return m, errors.New("migration_manifest_invalid")
	}
	return m, nil
}
func Save(path string, m Manifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
