package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

const adminHelp = `Local administrator CLI (global --config/--env-file precede command):
  app create --name NAME --feishu-app-id ID --secret-env ENV --workspace DIR --profile ALIAS [--mode work|companion] [--trigger all|mention_only] [--enabled]
  app show --app NAME_OR_ID
  app update --app NAME_OR_ID [--new-name NAME] [--secret-env ENV] [--workspace DIR] [--profile ALIAS] [--mode MODE] [--trigger MODE] [--enabled=true|false]
  app enable|disable|archive|delete|restore --app NAME_OR_ID
  app list; app show --app NAME_OR_ID (active/pending versions, credentials omitted)
  provider|model|profile list|show|check [--name NAME] (configuration checks, no model request)
  provider|model|profile create --name NAME [--from EXISTING] [--file SPEC.yaml|-]
  provider|model|profile update --name NAME --file PATCH.yaml|-
  provider|model|profile delete --name NAME (referenced definitions cannot be deleted)
  profile set --name ALIAS --effort LEVEL (empty string resets runtime default)
  config timeouts show
  config timeouts set [--run 5h] [--model-request 5h]
  service status|start|stop
  service restart --after 1m [--after-run RUN_ID]
  service restart-status [--id TICKET]
  service restart-cancel --id TICKET
Receiver/lifecycle changes apply on startup. Agent catalog/Profile-only pending support config reload; group changes apply to the next batch. Stop is immediate; use restart for safe delayed maintenance.
`

func isAdmin(rest []string) bool {
	if len(rest) < 2 {
		return false
	}
	if rest[0] == "service" || rest[0] == "provider" || rest[0] == "profile" || rest[0] == "model" || rest[0] == "config" && rest[1] == "timeouts" {
		return true
	}
	if rest[0] == "app" {
		switch rest[1] {
		case "list", "create", "show", "update", "enable", "disable", "archive", "delete", "restore":
			return true
		}
	}
	return false
}

func runAdmin(rest []string, path, env string, out io.Writer) error {
	for _, s := range rest[1:] {
		if s == "--help" || s == "-h" {
			_, e := fmt.Fprint(out, adminHelp)
			return e
		}
	}
	if rest[0] == "provider" || rest[0] == "profile" || rest[0] == "model" {
		return runDefinitions(rest, path, env, out)
	}
	c, err := config.Load(path, env)
	if err != nil {
		return err
	}
	emit := func(v any) error { return json.NewEncoder(out).Encode(v) }
	if rest[0] == "config" {
		if len(rest) < 3 {
			return errors.New("expected timeouts show or set")
		}
		if rest[2] == "show" && len(rest) == 3 {
			return emit(map[string]any{"configured": c.Timeouts.Values(), "activation": "startup; /status shows active budgets", "model_request_scope": "Claude API_TIMEOUT_MS; AGY relay; Codex custom provider stream idle. Native Codex builtin stream idle is runtime-controlled; Run timeout still applies."})
		}
		if rest[2] != "set" {
			return errors.New("unknown timeout operation")
		}
		fs := flag.NewFlagSet("timeouts", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		run := fs.Duration("run", c.Timeouts.Run, "")
		model := fs.Duration("model-request", c.Timeouts.ModelRequest, "")
		if fs.Parse(rest[3:]) != nil || fs.NArg() != 0 {
			return errors.New("invalid timeout flags")
		}
		var rp, mp *time.Duration
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "run" {
				rp = run
			}
			if f.Name == "model-request" {
				mp = model
			}
		})
		t, e := config.SetLongTimeouts(path, env, rp, mp)
		if e != nil {
			return e
		}
		return emit(map[string]any{"configured": t.Values(), "restart_required": true})
	}
	if rest[0] == "service" {
		return serviceCommand(rest[1:], path, env, c, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := storage.Open(ctx, c.Database)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.VerifySchema(ctx); err != nil {
		return err
	}
	if rest[1] == "list" {
		if len(rest) != 2 {
			return errors.New("unexpected app list flags")
		}
		views, e := s.AppViews(ctx)
		if e != nil {
			return e
		}
		var result []map[string]any
		for _, v := range views {
			raw, _ := json.Marshal(v.App)
			row := map[string]any{}
			_ = json.Unmarshal(raw, &row)
			alias := v.ProfileAlias
			if alias == "" {
				alias = c.AppProfiles[v.App.Name]
			}
			row["profile_alias"] = alias
			row["archived"] = v.Archived
			row["version"] = v.Version
			row["applied_version"] = v.AppliedVersion
			row["pending"] = v.Pending
			row["restart_required"] = v.RestartRequired
			result = append(result, row)
		}
		return emit(result)
	}
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	identity := fs.String("app", "", "")
	name := fs.String("name", "", "")
	newName := fs.String("new-name", "", "")
	platform := fs.String("feishu-app-id", "", "")
	secretEnv := fs.String("secret-env", "", "")
	cwd := fs.String("workspace", "", "")
	profile := fs.String("profile", "", "")
	mode := fs.String("mode", "work", "")
	trigger := fs.String("trigger", "all", "")
	enabled := fs.Bool("enabled", false, "")
	if fs.Parse(rest[2:]) != nil || fs.NArg() != 0 {
		return errors.New("invalid app flags")
	}
	specified := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { specified[f.Name] = true })
	operation := rest[1]
	if operation == "show" {
		if len(specified) != 1 || *identity == "" {
			return errors.New("app show requires --app")
		}
		v, e := s.AppView(ctx, *identity)
		if e != nil {
			return e
		}
		if v.ProfileAlias == "" {
			v.ProfileAlias = c.AppProfiles[v.App.Name]
		}
		return emit(v)
	}
	var secret string
	if specified["secret-env"] {
		secret, err = config.ResolveEnvValue(env, *secretEnv)
		if err != nil || secret == "" {
			return errors.New("app_secret_env_missing")
		}
	}
	validate := func(w *storage.AppSettings) error {
		p, e := c.ProfileByAlias(w.ProfileAlias)
		if e != nil {
			return e
		}
		w.App.Model = p.Model
		if w.App.ReasoningEffort == "" {
			w.App.ReasoningEffort = "high"
		}
		return nil
	}
	if operation == "create" {
		if specified["new-name"] {
			return errors.New("create uses --name")
		}
		if *identity != "" || *name == "" || *platform == "" || secret == "" || *cwd == "" || *profile == "" {
			return errors.New("app create requires name, feishu-app-id, secret-env, workspace and profile")
		}
		w := storage.AppSettings{App: domain.App{Name: *name, FeishuAppID: *platform, FeishuAppSecret: secret, WorkspaceDir: *cwd, WorkspaceMode: *mode, GroupMessageTriggerMode: *trigger, Enabled: *enabled}, ProfileAlias: *profile}
		if err = validate(&w); err != nil {
			return err
		}
		v, e := s.CreateManagedApp(ctx, w)
		if e != nil {
			return e
		}
		return emit(v)
	}
	if *identity == "" {
		return errors.New("app identity required")
	}
	if operation != "update" && len(specified) != 1 {
		return errors.New("lifecycle operation accepts only --app")
	}
	if operation == "update" && (len(specified) < 2 || specified["feishu-app-id"]) {
		return errors.New("update requires an explicit field; platform identity is immutable")
	}
	if operation == "update" && specified["name"] {
		return errors.New("update uses --new-name")
	}
	v, err := s.ChangeApp(ctx, *identity, func(w *storage.AppSettings) error {
		if w.ProfileAlias == "" {
			w.ProfileAlias = c.AppProfiles[w.App.Name]
			if w.ProfileAlias == "" && len(c.EngineProfiles) == 0 {
				w.ProfileAlias = "mock"
			}
		}
		switch operation {
		case "update":
			if specified["new-name"] {
				w.App.Name = *newName
			}
			if specified["workspace"] {
				w.App.WorkspaceDir = *cwd
			}
			if specified["profile"] {
				w.ProfileAlias = *profile
			}
			if specified["mode"] {
				w.App.WorkspaceMode = *mode
			}
			if specified["trigger"] {
				w.App.GroupMessageTriggerMode = *trigger
			}
			if specified["enabled"] {
				w.App.Enabled = *enabled
			}
			if specified["secret-env"] {
				w.App.FeishuAppSecret = secret
			}
			if w.Archived && w.App.Enabled {
				return errors.New("restore_app_before_enabling")
			}
		case "enable":
			if w.Archived {
				return errors.New("restore_app_before_enabling")
			}
			w.App.Enabled = true
		case "disable":
			w.App.Enabled = false
		case "archive", "delete":
			w.Archived = true
			w.App.Enabled = false
		case "restore":
			if w.Archived {
				w.Archived = false
				w.App.Enabled = false
			}
		default:
			return errors.New("unknown app operation")
		}
		return validate(w)
	})
	if err != nil {
		return err
	}
	return emit(v)
}
