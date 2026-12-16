package adoption

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func (t Tool) stopped(ctx context.Context, m Manifest) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return errors.New("offline_process_check_unavailable")
	}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || pid == os.Getpid() {
			continue
		}
		exe, _ := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if strings.HasPrefix(exe, filepath.Join(m.SourceRoot, "runtime")+string(filepath.Separator)) {
			return errors.New("legacy_deployment_still_running")
		}
		if filepath.Base(exe) == "anybot-server" {
			raw, _ := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			for _, arg := range bytes.Split(raw, []byte{0}) {
				if string(arg) == m.TargetConfig {
					return errors.New("target_deployment_still_running")
				}
			}
		}
	}
	var busy int
	if err = t.Store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM messages WHERE status IN ('received','processing','running','queued'))+(SELECT COUNT(*) FROM scheduled_task_runs WHERE state IN ('claimed','queued','running'))`).Scan(&busy); err != nil {
		return errors.New("legacy_inflight_check_failed")
	}
	if busy != 0 {
		return errors.New("legacy_inflight_work_requires_settlement")
	}
	return nil
}

func copyFile(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(output, input); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}
func mysqlOptions(dir string, c config.Database) (string, func(), error) {
	f, err := os.CreateTemp(dir, ".mysql-client-")
	if err != nil {
		return "", nil, err
	}
	escape := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`).Replace(s) + `"`
	}
	_, err = fmt.Fprintf(f, "[client]\nhost=%s\nport=%d\nuser=%s\npassword=%s\nprotocol=tcp\n", escape(c.Host), c.Port, escape(c.User), escape(c.Password))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", nil, err
	}
	return "--defaults-extra-file=" + f.Name(), func() { _ = os.Remove(f.Name()) }, nil
}
func (t Tool) dump(ctx context.Context, path string) error {
	option, cleanup, err := mysqlOptions(filepath.Dir(path), t.Config.Database)
	if err != nil {
		return err
	}
	defer cleanup()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.CommandContext(ctx, "mysqldump", option, "--single-transaction", "--no-tablespaces", "--set-gtid-purged=OFF", "--hex-blob", "--routines", "--events", "--triggers", "--skip-comments", t.Config.Database.Name)
	cmd.Stdout = f
	if cmd.Run() != nil {
		return errors.New("migration_sql_backup_failed")
	}
	return f.Close()
}

func (t Tool) Backup(ctx context.Context, m Manifest) (Manifest, error) {
	if m.Phase != "checked" {
		return m, errors.New("migration_check_required")
	}
	if err := t.stopped(ctx, m); err != nil {
		return m, err
	}
	if err := VerifyTables(ctx, t.Store.DB, m, false); err != nil {
		return m, err
	}
	backup := filepath.Join(filepath.Dir(t.ManifestPath), "backup")
	if err := os.MkdirAll(backup, 0700); err != nil {
		return m, err
	}
	m.SQLBackup = filepath.Join(backup, "legacy.sql")
	if err := t.dump(ctx, m.SQLBackup); err != nil {
		return m, err
	}
	var err error
	m.SQLDigest, err = config.FileDigest(m.SQLBackup)
	if err != nil {
		return m, err
	}
	roots := append([]string{m.SourceConfig, m.SourceEnv, m.TargetConfig, m.TargetEnv}, m.ResourceRoots...)
	// runtime/ also contains the live Docker MySQL data directory, sockets and
	// obsolete builds. SQL is backed up consistently above; keep only the actual
	// legacy service binary and the frozen engine executables, never raw DB files.
	for _, path := range []string{filepath.Join(m.SourceRoot, "runtime", "codex_workspace_bot"), filepath.Join(m.SourceRoot, "bot_controller.sh"), filepath.Join(m.SourceRoot, "migrations")} {
		if _, err := os.Stat(path); err == nil {
			roots = append(roots, path)
		}
	}
	for _, c := range m.Channels {
		if c.Profile.RuntimeExecutable != "" {
			real, err := filepath.EvalSymlinks(c.Profile.RuntimeExecutable)
			if err != nil {
				return m, errors.New("migration_runtime_link_unavailable")
			}
			if real != c.Profile.RuntimeExecutable {
				if m.RuntimeLinks == nil {
					m.RuntimeLinks = map[string]string{}
				}
				m.RuntimeLinks[c.Profile.RuntimeExecutable] = real
			}
			roots = append(roots, real)
		}
	}
	if len(m.SharedNativeFiles) > 0 {
		if err = validateSharedNativeFiles(m, m.SharedNativeFiles); err != nil {
			return m, err
		}
		roots = append(roots, m.SharedNativeFiles...)
	} else {
		for _, c := range m.Channels {
			if c.NativeID != "" {
				roots = append(roots, c.StateDirectory)
			}
		}
	}
	seen := map[string]bool{}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return m, errors.New("absolute_resource_root_required")
		}
		err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == filepath.Dir(t.ManifestPath) && entry.IsDir() {
				return filepath.SkipDir
			}
			if entry.IsDir() {
				return nil
			}
			// Preserve the original runtime's complete state privately for rollback,
			// including login files. Never translate or install them in another runtime.
			if seen[path] {
				return nil
			}
			seen[path] = true
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return errors.New("migration_resource_requires_regular_file")
			}
			target := filepath.Join(backup, "resources", fmt.Sprintf("%08d", len(m.Resources)))
			if err = copyFile(path, target); err != nil {
				return err
			}
			digest, err := config.FileDigest(path)
			if err != nil {
				return err
			}
			copied, err := config.FileDigest(target)
			if err != nil || copied != digest {
				return errors.New("migration_resource_backup_mismatch")
			}
			m.Resources = append(m.Resources, Resource{Path: path, Backup: target, Digest: digest, Mode: uint32(info.Mode().Perm())})
			return nil
		})
		if err != nil {
			return m, errors.New("migration_resource_backup_failed")
		}
	}
	m.Phase = "backed_up"
	return m, Save(t.ManifestPath, m)
}

// The shared login/state root may also serve unrelated running Codex clients.
// Explicit bounded files avoid copying their worktrees/cache/history. Original
// transcripts and login/config are mandatory; metadata snapshots can be supplied
// as additional resource roots. This mode cannot use destructive root restore.
func validateSharedNativeFiles(m Manifest, files []string) error {
	set := map[string]bool{}
	for _, path := range files {
		info, err := os.Lstat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
			return errors.New("shared_native_regular_absolute_files_required")
		}
		set[filepath.Clean(path)] = true
	}
	for _, c := range m.Channels {
		if c.NativeID == "" {
			continue
		}
		root := filepath.Clean(c.StateDirectory)
		if !set[filepath.Join(root, "auth.json")] || !set[filepath.Join(root, "config.toml")] {
			return errors.New("shared_native_auth_and_config_required")
		}
		found := false
		for path := range set {
			if strings.HasPrefix(path, root+string(filepath.Separator)) && strings.HasSuffix(path, ".jsonl") && strings.Contains(filepath.Base(path), c.NativeID) {
				found = true
			}
		}
		if !found {
			return errors.New("shared_native_original_transcript_required")
		}
	}
	return nil
}

func verifyBackup(m Manifest) error {
	digest, err := config.FileDigest(m.SQLBackup)
	if err != nil || digest != m.SQLDigest {
		return errors.New("migration_sql_backup_mismatch")
	}
	for _, r := range m.Resources {
		digest, err = config.FileDigest(r.Backup)
		if err != nil || digest != r.Digest {
			return errors.New("migration_resource_backup_mismatch")
		}
	}
	return nil
}
