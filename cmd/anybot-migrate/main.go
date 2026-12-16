package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/adoption"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"os"
	"path/filepath"
	"time"
)

type paths []string

func (p *paths) String() string { return "explicit private resources" }
func (p *paths) Set(value string) error {
	absolute, err := filepath.Abs(value)
	if err != nil {
		return err
	}
	*p = append(*p, absolute)
	return nil
}

func main() { os.Exit(run()) }
func run() int {
	flags := flag.NewFlagSet("migrate_from_codex", flag.ContinueOnError)
	check := flags.Bool("check", false, "inventory and freeze, no business-table writes")
	backup := flags.Bool("backup", false, "backup stopped source")
	apply := flags.Bool("apply", false, "apply the frozen offline mapping")
	verify := flags.Bool("verify", false, "all original resumes, real Feishu readback and ledger verification")
	restore := flags.Bool("restore", false, "save current state and restore backup")
	manifest := flags.String("manifest", "", "private manifest path")
	expected := flags.String("expected-database", "", "exact explicit database target")
	target := flags.String("config", "", "equivalent new runtime template for check")
	env := flags.String("env-file", "", "target literal env file")
	source := flags.String("source-root", "", "old deployment root")
	sourceConfig := flags.String("source-config", "", "old configuration")
	sourceEnv := flags.String("source-env-file", "", "old literal env file")
	base := flags.String("base-profile", "", "one equivalent Codex runtime Profile template")
	casesPath := flags.String("cases", "", "private JSON verification-case array")
	stopped := flags.Bool("confirm-source-stopped", false, "all old Receiver/Scheduler processes are stopped")
	restoreConfirmed := flags.Bool("confirm-restore", false, "new service stopped; preserve current state then restore")
	var roots paths
	flags.Var(&roots, "resource-root", "additional necessary local resource root; repeatable")
	var nativeFiles paths
	flags.Var(&nativeFiles, "shared-native-file", "bounded file in shared native root; repeatable, disables whole-root restore")
	if err := flags.Parse(os.Args[1:]); err != nil {
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "migration_error:", err); return 1 }
	count := 0
	for _, v := range []bool{*check, *backup, *apply, *verify, *restore} {
		if v {
			count++
		}
	}
	if count != 1 || flags.NArg() != 0 || *manifest == "" || *expected == "" {
		return fail(fmt.Errorf("one_action_manifest_and_exact_database_required"))
	}
	absolute := func(path string) string {
		if path == "" {
			return ""
		}
		p, _ := filepath.Abs(path)
		return p
	}
	*manifest = absolute(*manifest)
	var m adoption.Manifest
	var err error
	if !*check {
		m, err = adoption.Read(*manifest)
		if err != nil {
			return fail(err)
		}
		if m.Database != *expected {
			return fail(fmt.Errorf("migration_database_mismatch"))
		}
		*target, *env = m.TargetConfig, m.TargetEnv
	}
	if *check && (*target == "" || *env == "" || *source == "" || *sourceConfig == "" || *sourceEnv == "" || *base == "") {
		return fail(fmt.Errorf("source_and_equivalent_target_template_required"))
	}
	if (*backup || *apply || *verify || *restore) && !*stopped {
		return fail(fmt.Errorf("explicit_source_stop_acknowledgement_required"))
	}
	if *restore && !*restoreConfirmed {
		return fail(fmt.Errorf("explicit_restore_acknowledgement_required"))
	}
	cfg, err := config.LoadForMigration(*target, *env)
	if err != nil {
		return fail(err)
	}
	if cfg.Database.Name != *expected {
		return fail(fmt.Errorf("migration_database_mismatch"))
	}
	cfg.Database.AdoptionManifest = *manifest
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Hour)
	defer cancel()
	store, err := storage.OpenForMigration(ctx, cfg.Database, *expected)
	if err != nil {
		return fail(err)
	}
	defer store.Close()
	t := adoption.Tool{Store: store, Config: cfg, SourceRoot: absolute(*source), SourceConfig: absolute(*sourceConfig), SourceEnv: absolute(*sourceEnv), TargetConfig: absolute(*target), TargetEnv: absolute(*env), ManifestPath: *manifest, SharedNativeFiles: nativeFiles}
	if *check {
		var cases []adoption.VerifyCase
		if *casesPath != "" {
			raw, e := os.ReadFile(*casesPath)
			if e != nil || json.Unmarshal(raw, &cases) != nil {
				return fail(fmt.Errorf("verification_cases_invalid"))
			}
		}
		t, err = t.PrepareTarget(ctx, *base)
		if err == nil {
			m, err = t.Check(ctx, roots, cases)
		}
	} else {
		t.SourceRoot, t.SourceConfig, t.SourceEnv = m.SourceRoot, m.SourceConfig, m.SourceEnv
		switch {
		case *backup:
			m, err = t.Backup(ctx, m)
		case *apply:
			m, err = t.Apply(ctx, m)
		case *verify:
			m, err = t.Verify(ctx, m)
		case *restore:
			m, err = t.Restore(ctx, m)
		}
	}
	if err != nil {
		return fail(err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"migration_id": m.MigrationID, "database": m.Database, "phase": m.Phase, "tables": len(m.Tables), "channels": len(m.Channels), "target_config": m.TargetConfig})
	return 0
}
