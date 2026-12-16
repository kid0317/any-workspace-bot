// anybot is the local administrator CLI. Global flags precede subcommands.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/history"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
func run(args []string, out, errs io.Writer) int {
	fs := flag.NewFlagSet("anybot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("config", ".private/dev/config.yaml", "configuration path")
	env := fs.String("env-file", ".private/dev/env", "literal environment file")
	fail := func(err error) int { fmt.Fprintln(errs, "anybot:", err); return 1 }
	if fs.Parse(args) != nil {
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Fprint(out, adminHelp+historyHelp+channelHelp)
			return 0
		}
		return fail(fmt.Errorf("invalid global flags"))
	}
	rest := fs.Args()
	if len(rest) > 0 && (rest[0] == "channel" || len(rest) > 1 && rest[0] == "config" && rest[1] == "reload") {
		for _, arg := range rest {
			if arg == "--help" || arg == "-h" {
				fmt.Fprint(out, channelHelp)
				return 0
			}
		}
		if err := runChannel(rest, *path, *env, out); err != nil {
			return fail(err)
		}
		return 0
	}
	if isAdmin(rest) {
		if err := runAdmin(rest, *path, *env, out); err != nil {
			return fail(err)
		}
		return 0
	}
	if len(rest) >= 2 && rest[0] == "history" {
		for _, arg := range rest[1:] {
			if arg == "--help" || arg == "-h" {
				fmt.Fprint(out, historyHelp)
				return 0
			}
		}
	}
	if len(rest) < 2 {
		return fail(fmt.Errorf("expected config endpoint, config log-file, db migrate, app list or app import-legacy"))
	}
	command := rest[0] + " " + rest[1]
	if command == "config startup-seconds" && len(rest) == 2 {
		c, e := config.Load(*path, *env)
		if e != nil {
			return fail(e)
		}
		fmt.Fprintln(out, int((c.Timeouts.Startup+time.Second-1)/time.Second))
		return 0
	}
	var modeApp, groupMode string
	if command == "app group-mode" {
		var err error
		modeApp, groupMode, err = parseGroupMode(rest[2:])
		if err != nil {
			return fail(err)
		}
	}
	var historyOperation string
	var historyArguments json.RawMessage
	if rest[0] == "history" {
		var err error
		historyOperation, historyArguments, err = parseHistory(rest[1], rest[2:])
		if err != nil {
			return fail(err)
		}
	}
	if historyOperation == "" && command != "app group-mode" && command != "config endpoint" && command != "config log-file" && command != "db migrate" && command != "app list" && command != "app import-legacy" {
		return fail(fmt.Errorf("unknown command"))
	}
	if historyOperation == "" && command != "app group-mode" && command != "app import-legacy" && len(rest) != 2 {
		return fail(fmt.Errorf("unexpected command arguments"))
	}
	cfg, err := config.Load(*path, *env)
	if err != nil {
		return fail(err)
	}
	if command == "config endpoint" {
		if _, err := fmt.Fprintln(out, cfg.Endpoint()); err != nil {
			return 1
		}
		return 0
	}
	if command == "config log-file" {
		if _, err := fmt.Fprintln(out, filepath.Join(cfg.Logging.Directory, "anybot.log")); err != nil {
			return 1
		}
		return 0
	}
	var imported importRequest
	if command == "app import-legacy" {
		imported, err = parseImport(rest[2:], *env)
		if err != nil {
			return fail(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, cfg.Database)
	if err != nil {
		return fail(err)
	}
	defer store.Close()
	if historyOperation != "" {
		if err := store.VerifySchema(ctx); err != nil {
			return fail(err)
		}
		protector, secrets, err := historyProtector(*env)
		if err != nil {
			return fail(err)
		}
		secrets = append(secrets, cfg.Secrets()...)
		for alias := range cfg.EngineProfiles {
			profile, err := cfg.ProfileByAlias(alias)
			if err != nil {
				return fail(err)
			}
			if profile.CredentialRef == "" {
				continue
			}
			secret, resolveErr := config.ResolveEnvValue(*env, profile.CredentialRef)
			if resolveErr != nil {
				return fail(fmt.Errorf("history credentials unavailable"))
			}
			secrets = append(secrets, secret)
		}
		apps, err := store.ListApps(ctx)
		if err != nil {
			return fail(fmt.Errorf("history unavailable"))
		}
		for _, app := range apps {
			secrets = append(secrets, app.FeishuAppSecret)
		}
		service := history.Service{DB: store.DB, Secrets: func() []string { return secrets }, RunLogDirectory: filepath.Join(filepath.Dir(cfg.Logging.Directory), "run-events"), LegacySources: cfg.Database.AdoptionManifest != ""}
		if protector != nil {
			service.Protector = protector
		}
		result, err := service.Query(ctx, historyOperation, historyArguments)
		if err != nil {
			return fail(err)
		}
		if _, err := fmt.Fprintln(out, string(result)); err != nil {
			return fail(fmt.Errorf("output failed"))
		}
		return 0
	}
	switch command {
	case "app group-mode":
		if err := store.VerifySchema(ctx); err != nil {
			return fail(err)
		}
		_, err := store.ChangeApp(ctx, modeApp, func(w *storage.AppSettings) error {
			if w.ProfileAlias == "" {
				w.ProfileAlias = cfg.AppProfiles[w.App.Name]
				if w.ProfileAlias == "" && len(cfg.EngineProfiles) == 0 {
					w.ProfileAlias = "mock"
				}
			}
			if _, e := cfg.ProfileByAlias(w.ProfileAlias); e != nil {
				return e
			}
			w.App.GroupMessageTriggerMode = groupMode
			return nil
		})
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(out, "group trigger mode saved; start the service to apply")
		return 0
	case "db migrate":
		if err := store.Migrate(ctx); err != nil {
			return fail(err)
		}
		fmt.Fprintln(out, "development schema migrated")
		return 0
	case "app list":
		if err := store.VerifySchema(ctx); err != nil {
			return fail(err)
		}
		apps, err := store.ListApps(ctx)
		if err != nil {
			return fail(err)
		}
		if json.NewEncoder(out).Encode(apps) != nil {
			return fail(fmt.Errorf("output failed"))
		}
		return 0
	case "app import-legacy":
		if err := store.VerifySchema(ctx); err != nil {
			return fail(err)
		}
		result, err := store.ImportLegacy(ctx, imported.source, imported.name, imported.override)
		if err != nil {
			return fail(err)
		}
		if json.NewEncoder(out).Encode(result) != nil {
			return fail(fmt.Errorf("output failed"))
		}
		return 0
	}
	return 1
}

type importRequest struct {
	source   config.Database
	name     string
	override *storage.IdentityOverride
}

func parseImport(args []string, envFile string) (importRequest, error) {
	var request importRequest
	fs := flag.NewFlagSet("import-legacy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sourcePath := fs.String("source-config", "", "old configuration path")
	sourceEnv := fs.String("source-env-file", "", "old literal environment file")
	name := fs.String("name", "", "single source App name")
	targetName := fs.String("target-name", "", "explicit test App name")
	targetID := fs.String("target-id", "", "explicit test local ID")
	appEnv := fs.String("feishu-app-id-env", "", "test App ID env name")
	secretEnv := fs.String("feishu-secret-env", "", "test App Secret env name")
	if fs.Parse(args) != nil || len(fs.Args()) != 0 || *sourcePath == "" || *name == "" {
		return request, fmt.Errorf("invalid import arguments")
	}
	if *targetName != "" || *targetID != "" || *appEnv != "" || *secretEnv != "" {
		if *targetName == "" || *targetID == "" || *appEnv == "" || *secretEnv == "" {
			return request, fmt.Errorf("test App override requires all four identity options")
		}
		appID, err := config.ResolveEnvValue(envFile, *appEnv)
		if err != nil {
			return request, err
		}
		secret, err := config.ResolveEnvValue(envFile, *secretEnv)
		if err != nil {
			return request, err
		}
		if appID == "" || secret == "" {
			return request, fmt.Errorf("test App identity environment is missing")
		}
		request.override = &storage.IdentityOverride{ID: *targetID, Name: *targetName, FeishuAppID: appID, FeishuAppSecret: secret}
	}
	source, err := config.LoadLegacyDatabase(*sourcePath, *sourceEnv)
	if err != nil {
		return request, err
	}
	if source.Name == config.DevelopmentDatabase {
		return request, fmt.Errorf("source and target database must be distinct")
	}
	request.name = *name
	request.source = source
	return request, nil
}
