package adoption

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

func (t Tool) Restore(ctx context.Context, m Manifest) (Manifest, error) {
	if len(m.SharedNativeFiles) > 0 {
		return m, errors.New("shared_native_manual_recovery_required_preserve_unrelated_clients")
	}
	if m.SQLBackup == "" {
		return m, errors.New("migration_backup_required")
	}
	if err := t.stopped(ctx, m); err != nil {
		return m, err
	}
	if err := verifyBackup(m); err != nil {
		return m, err
	}
	// Always save the complete current database before replacing it. New data
	// remains available even when the operator explicitly restores old state.
	post := filepath.Join(filepath.Dir(t.ManifestPath), "before-restore")
	if err := os.Mkdir(post, 0700); err != nil {
		return m, errors.New("restore_snapshot_directory_exists_or_unavailable")
	}
	if err := t.dump(ctx, filepath.Join(post, "current.sql")); err != nil {
		return m, err
	}
	for _, r := range m.Resources {
		if _, err := os.Stat(r.Path); err == nil {
			if err = copyFile(r.Path, filepath.Join(post, "resources", filepath.Base(r.Backup))); err != nil {
				return m, err
			}
		} else if !os.IsNotExist(err) {
			return m, err
		}
	}
	rows, err := t.Store.DB.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE'`)
	if err != nil {
		return m, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return m, err
		}
		tables = append(tables, name)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return m, err
	}
	rows.Close()
	conn, err := t.Store.DB.Conn(ctx)
	if err != nil {
		return m, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS=0`); err != nil {
		return m, err
	}
	defer conn.ExecContext(context.Background(), `SET FOREIGN_KEY_CHECKS=1`)
	for _, name := range tables {
		if _, err = conn.ExecContext(ctx, "DROP TABLE "+identifier(name)); err != nil {
			return m, errors.New("migration_restore_drop_failed")
		}
	}
	if _, err = conn.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS=1`); err != nil {
		return m, err
	}
	if err = conn.Close(); err != nil {
		return m, err
	}
	option, cleanup, err := mysqlOptions(post, t.Config.Database)
	if err != nil {
		return m, err
	}
	defer cleanup()
	sql, err := os.Open(m.SQLBackup)
	if err != nil {
		return m, err
	}
	defer sql.Close()
	cmd := exec.CommandContext(ctx, "mysql", option, t.Config.Database.Name)
	cmd.Stdin = sql
	if cmd.Run() != nil {
		return m, errors.New("migration_sql_restore_failed")
	}
	for _, r := range m.Resources {
		if err = copyFile(r.Backup, r.Path); err != nil {
			return m, err
		}
		if err = os.Chmod(r.Path, os.FileMode(r.Mode)); err != nil {
			return m, err
		}
	}
	if err = VerifyTables(ctx, t.Store.DB, m, false); err != nil {
		return m, err
	}
	m.Phase = "restored"
	return m, Save(t.ManifestPath, m)
}
