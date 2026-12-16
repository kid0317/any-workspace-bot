package adoption

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/adapters/runner"
	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"gopkg.in/yaml.v3"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Tool struct {
	Store                                                                      *storage.Store
	Config                                                                     config.Config
	SourceRoot, SourceConfig, SourceEnv, TargetConfig, TargetEnv, ManifestPath string
	SharedNativeFiles                                                          []string
}

func checkLegacySchema(ctx context.Context, db *sql.DB, root string) error {
	files, err := filepath.Glob(filepath.Join(root, "migrations", "*.sql"))
	if err != nil || len(files) != 11 {
		return errors.New("legacy_001_through_011_required")
	}
	for _, path := range files {
		var stored sql.NullString
		if err = db.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE version=?`, filepath.Base(path)).Scan(&stored); err != nil {
			return errors.New("legacy_schema_version_missing")
		}
		digest, err := config.FileDigest(path)
		if err != nil || !stored.Valid || digest != stored.String {
			return errors.New("legacy_schema_checksum_mismatch")
		}
	}
	return nil
}

func (t Tool) Check(ctx context.Context, roots []string, cases []VerifyCase) (Manifest, error) {
	var m Manifest
	if _, err := os.Stat(t.ManifestPath); !os.IsNotExist(err) {
		return m, errors.New("manifest_already_exists_choose_new_check_directory")
	}
	if err := checkLegacySchema(ctx, t.Store.DB, t.SourceRoot); err != nil {
		return m, err
	}
	var pending int
	if err := t.Store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM scheduled_tasks WHERE payload_text IS NULL OR creator_open_id IS NULL)+(SELECT COUNT(*) FROM scheduled_task_runs WHERE payload_text IS NULL)+(SELECT COUNT(*) FROM scheduled_task_tool_calls WHERE state='succeeded' AND result_text IS NULL AND result_enc IS NOT NULL)`).Scan(&pending); err != nil || pending != 0 {
		return m, errors.New("legacy_plaintext_conversion_required_start_source_version_then_recheck")
	}
	sourceDB, err := config.LoadLegacyDatabase(t.SourceConfig, t.SourceEnv)
	if err != nil || sourceDB.Host != t.Config.Database.Host || sourceDB.Port != t.Config.Database.Port || sourceDB.Name != t.Config.Database.Name || sourceDB.User != t.Config.Database.User || sourceDB.Password != t.Config.Database.Password {
		return m, errors.New("offline_takeover_requires_same_explicit_database")
	}
	digest, err := config.FileDigest(t.TargetConfig)
	if err != nil {
		return m, err
	}
	m = Manifest{AdoptionHeader: config.AdoptionHeader{MigrationID: uuid.NewString(), Database: t.Config.Database.Name, ConfigDigest: digest, Phase: "checked"}, CreatedAt: time.Now().UTC(), SourceRoot: t.SourceRoot, SourceConfig: t.SourceConfig, SourceEnv: t.SourceEnv, TargetConfig: t.TargetConfig, TargetEnv: t.TargetEnv, ResourceRoots: roots, Cases: cases}
	var source struct {
		Codex struct {
			Command string `yaml:"command"`
		} `yaml:"codex"`
	}
	raw, err := os.ReadFile(t.SourceConfig)
	if err != nil || yaml.Unmarshal(raw, &source) != nil {
		return m, errors.New("source_configuration_unavailable")
	}
	if source.Codex.Command == "" {
		source.Codex.Command = "codex"
	}
	command, err := exec.LookPath(source.Codex.Command)
	if err != nil {
		return m, errors.New("legacy_runtime_unavailable")
	}
	oldEnv, err := config.ReadEnvFile(t.SourceEnv)
	if err != nil {
		return m, err
	}
	state := oldEnv["CODEX_HOME"]
	if state == "" {
		state = filepath.Join(os.Getenv("HOME"), ".codex")
	}
	channels, err := t.Store.DB.QueryContext(ctx, `SELECT c.id,c.app_id,c.chat_id,c.chat_type,COALESCE(c.codex_thread_id,''),c.codex_tool_catalog_version,c.updated_at,a.name,a.model,a.reasoning_effort,a.workspace_dir FROM chat_groups c JOIN apps a ON a.id=c.app_id ORDER BY c.id`)
	if err != nil {
		return m, errors.New("legacy_channels_unavailable")
	}
	for channels.Next() {
		var c Channel
		var appName, model, effort string
		if err = channels.Scan(&c.ID, &c.AppID, &c.ChatID, &c.ChatType, &c.NativeID, &c.Catalog, &c.UpdatedAt, &appName, &model, &effort, &c.Workspace); err != nil {
			channels.Close()
			return m, err
		}
		c.Alias = t.Config.AppProfiles[appName]
		c.Profile, err = channelconfig.Resolve(t.Config, domain.ChannelAgentProfile{Alias: c.Alias, ToolCatalog: &c.Catalog, Effort: &effort})
		if err != nil {
			channels.Close()
			return m, errors.New("legacy_app_profile_or_catalog_unmapped")
		}
		if c.Profile.Engine != "codex" || c.Profile.Model != model || c.Profile.RuntimeExecutable != command || c.Profile.StateDirectory() != state {
			channels.Close()
			return m, errors.New("legacy_runtime_model_or_state_directory_changed")
		}
		if err = runner.VerifyRuntime(c.Profile); err != nil {
			channels.Close()
			return m, err
		}
		c.StateDirectory = state
		c.Workspace, err = enginegateway.CanonicalWorkspace(c.Workspace)
		if err != nil {
			channels.Close()
			return m, err
		}
		m.Channels = append(m.Channels, c)
	}
	if err = channels.Err(); err != nil {
		channels.Close()
		return m, err
	}
	channels.Close()
	resources, err := t.Store.DB.QueryContext(ctx, `SELECT a.relative_path,apps.workspace_dir,COALESCE(a.sha256,'') FROM attachments a JOIN chat_groups c ON c.id=a.chat_group_id JOIN apps ON apps.id=c.app_id WHERE a.state='ready'`)
	if err != nil {
		return m, err
	}
	for resources.Next() {
		var path, workspace, expected string
		if err = resources.Scan(&path, &workspace, &expected); err != nil {
			resources.Close()
			return m, err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(workspace, path)
		}
		digest, e := config.FileDigest(path)
		if e != nil || (expected != "" && digest != expected) {
			resources.Close()
			return m, errors.New("legacy_ready_resource_missing_or_changed")
		}
		m.ResourceRoots = append(m.ResourceRoots, path)
	}
	if err = resources.Err(); err != nil {
		resources.Close()
		return m, err
	}
	resources.Close()
	for i := range m.Channels {
		c := &m.Channels[i]
		if err = t.oldResume(ctx, *c, oldEnv); err != nil {
			c.OldError = err.Error()
			_ = Save(t.ManifestPath+".failed", m)
			return m, errors.New("legacy_resume_not_proven_baseline_not_frozen")
		}
		if c.NativeID == "" {
			continue
		}
		c.Valid = true
		c.SessionID = uuid.NewString()
	}
	// Apps without a saved thread may still own schedules. Their effective
	// provider and authentication must be equivalent before accepting a template.
	apps, err := t.Store.ListApps(ctx)
	if err != nil {
		return m, err
	}
	for _, app := range apps {
		seen := false
		for _, c := range m.Channels {
			if c.AppID == app.ID {
				seen = true
				break
			}
		}
		if seen {
			continue
		}
		p, err := t.Config.ProfileByAlias(t.Config.AppProfiles[app.Name])
		if err != nil {
			return m, err
		}
		workspace, err := enginegateway.CanonicalWorkspace(app.WorkspaceDir)
		if err != nil {
			return m, err
		}
		if err = t.oldResume(ctx, Channel{Profile: p, Workspace: workspace, StateDirectory: state}, oldEnv); err != nil {
			return m, err
		}
	}
	rows, err := t.Store.DB.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' ORDER BY table_name`)
	if err != nil {
		return m, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return m, err
		}
		if strings.HasPrefix(name, "awb_") || name == "anybot_schema_migrations" {
			rows.Close()
			return m, errors.New("source_already_has_anybot_schema")
		}
		names = append(names, name)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return m, err
	}
	rows.Close()
	baselineDir := filepath.Join(filepath.Dir(t.ManifestPath), "baseline")
	if err = os.MkdirAll(baselineDir, 0700); err != nil {
		return m, err
	}
	all := sha256.New()
	for _, name := range names {
		table, err := metadata(ctx, t.Store.DB, name)
		if err != nil {
			return m, err
		}
		if name == "chat_groups" {
			for _, c := range m.Channels {
				for _, v := range cases {
					if c.AppID == v.AppID && c.ChatID == v.ChatID {
						table.MutableChannels = append(table.MutableChannels, c.ID)
					}
				}
			}
		}
		table, err = snapshot(ctx, t.Store.DB, table, baselineDir)
		if err != nil {
			return m, err
		}
		m.Tables = append(m.Tables, table)
		if err = json.NewEncoder(all).Encode(table); err != nil {
			return m, err
		}
	}
	m.BaselineDigest = hex.EncodeToString(all.Sum(nil))
	if len(t.SharedNativeFiles) > 0 {
		if err := validateSharedNativeFiles(m, t.SharedNativeFiles); err != nil {
			return m, err
		}
		m.SharedNativeFiles = append([]string(nil), t.SharedNativeFiles...)
	}
	return m, Save(t.ManifestPath, m)
}

func (t Tool) oldResume(ctx context.Context, c Channel, sourceEnv map[string]string) (resultErr error) {
	if c.Profile.ConnectionMode == "native_login" && filepath.Clean(c.Profile.AuthStateDir) != filepath.Clean(c.StateDirectory) {
		return errors.New("legacy_native_auth_root_changed")
	}
	env := map[string]string{"CODEX_HOME": c.StateDirectory}
	if c.Profile.CredentialRef != "" {
		key, err := config.ResolveEnvValue(t.SourceEnv, c.Profile.CredentialRef)
		if err != nil || key == "" {
			return errors.New("legacy_credential_unavailable")
		}
		env[c.Profile.CredentialRef] = key
	}
	// Preserve additional explicitly named old Codex API credentials, without
	// logging values or copying OAuth files to another authentication root.
	for _, key := range []string{"ANYBOT_PROVIDER_KEY", "OPENAI_API_KEY"} {
		if value, ok := sourceEnv[key]; ok {
			env[key] = value
		}
	}
	client, err := runner.Start([]string{c.Profile.RuntimeExecutable, "app-server", "--stdio"}, runner.Environment(os.Environ(), env), c.Workspace)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !client.Close(closeCtx) {
			resultErr = errors.New("legacy_probe_cleanup_unconfirmed")
		}
	}()
	call, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err = client.Call(call, "initialize", map[string]any{"clientInfo": map[string]string{"name": "anybot-offline-check", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}); err != nil {
		return errors.New("legacy_initialize_failed")
	}
	_ = client.Send(runner.Frame{Method: "initialized", Params: json.RawMessage(`{}`)})
	route, err := client.Call(call, "config/read", map[string]any{"includeLayers": false})
	if err != nil || t.checkProvider(route, c.Profile) != nil {
		return errors.New("legacy_provider_or_authentication_changed")
	}
	if c.NativeID == "" {
		return nil
	}
	raw, err := client.Call(call, "thread/resume", map[string]any{"threadId": c.NativeID, "cwd": c.Workspace, "model": c.Profile.Model, "approvalPolicy": "never", "sandbox": "danger-full-access"})
	if err != nil {
		return errors.New("legacy_thread_resume_failed")
	}
	var result struct {
		Thread                    struct{ ID string }
		Model, ModelProvider, Cwd string
	}
	if json.Unmarshal(raw, &result) != nil || result.Thread.ID != c.NativeID || result.Model != c.Profile.Model || result.ModelProvider != c.Profile.CodexProviderName() || result.Cwd != c.Workspace {
		return errors.New("legacy_thread_identity_or_provider_changed")
	}
	return nil
}

func (t Tool) checkProvider(raw json.RawMessage, p domain.Profile) error {
	var source struct {
		Config struct {
			Provider  string `json:"model_provider"`
			Providers map[string]struct {
				URL  string `json:"base_url"`
				Wire string `json:"wire_api"`
				Key  string `json:"env_key"`
			} `json:"model_providers"`
		} `json:"config"`
	}
	if json.Unmarshal(raw, &source) != nil {
		return errors.New("legacy_provider_config_invalid")
	}
	name := source.Config.Provider
	if name == "" {
		name = "openai"
	}
	if name != p.CodexProviderName() {
		return errors.New("legacy_provider_name_changed")
	}
	if p.ConnectionMode == "native_login" {
		if name != "openai" {
			return errors.New("legacy_native_provider_changed")
		}
		return nil
	}
	route, ok := source.Config.Providers[name]
	if !ok || strings.TrimRight(route.URL, "/") != strings.TrimRight(p.Endpoint, "/") || route.Wire != p.APIProtocol || route.Key != p.CredentialRef || route.Key == "" {
		return errors.New("legacy_provider_route_changed")
	}
	oldKey, err := config.ResolveEnvValue(t.SourceEnv, route.Key)
	newKey, nextErr := config.ResolveEnvValue(t.TargetEnv, p.CredentialRef)
	if err != nil || nextErr != nil || oldKey == "" || oldKey != newKey {
		return errors.New("legacy_provider_credential_changed")
	}
	return nil
}
