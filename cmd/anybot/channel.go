package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/application"
	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
)

const channelHelp = `  channel profile show|options|inherit --app NAME_OR_ID --channel GROUP_CHANNEL_ID
  channel profile set --app NAME_OR_ID --channel GROUP_CHANNEL_ID [--profile ALIAS | --engine ENGINE --provider PROVIDER --model MODEL] [--effort LEVEL] [--tool-catalog CATALOG]
  channel recover --app NAME_OR_ID --channel CHANNEL_ID --expected-run RUN_ID_OR_none --confirm-stopped --confirm-effects-reviewed
  config reload (Agent catalog/App Profile-only pending; running tasks keep snapshots)
Group changes apply to the next batch without restart. --effort '' uses runtime default.
`

func runChannel(args []string, path, env string, out io.Writer) error {
	if len(args) >= 2 && args[0] == "channel" && args[1] == "recover" {
		return runRecovery(args[2:], path, env, out)
	}
	operation := "reload"
	var req channelconfig.Request
	if len(args) > 0 && args[0] == "channel" {
		if len(args) < 3 || args[1] != "profile" {
			return errors.New("expected channel profile operation")
		}
		operation = args[2]
		if operation != "show" && operation != "options" && operation != "set" && operation != "inherit" {
			return errors.New("invalid channel profile operation")
		}
		fs := flag.NewFlagSet("channel profile", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&req.App, "app", "", "")
		fs.StringVar(&req.Channel, "channel", "", "")
		fs.StringVar(&req.Alias, "profile", "", "")
		fs.StringVar(&req.Engine, "engine", "", "")
		fs.StringVar(&req.Provider, "provider", "", "")
		fs.StringVar(&req.Model, "model", "", "")
		effort := fs.String("effort", "", "")
		catalog := fs.String("tool-catalog", "", "")
		if fs.Parse(args[3:]) != nil || fs.NArg() != 0 {
			return errors.New("invalid channel profile flags")
		}
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "effort" {
				req.Effort = effort
			}
			if f.Name == "tool-catalog" {
				req.ToolCatalog = catalog
			}
		})
		if operation != "options" && (req.App == "" || req.Channel == "") {
			return errors.New("app_and_group_channel_required")
		}
		if operation != "set" && (req.Alias != "" || req.Engine != "" || req.Provider != "" || req.Model != "" || req.Effort != nil || req.ToolCatalog != nil) {
			return errors.New("selection_only_valid_for_set")
		}
	} else if len(args) != 2 || args[0] != "config" || args[1] != "reload" {
		return errors.New("expected config reload")
	}
	raw, err := agentControl(path, env, operation, req)
	if err != nil {
		return err
	}
	_, err = out.Write(raw)
	return err
}
func agentControl(path, env, operation string, req channelconfig.Request) ([]byte, error) {
	return localControl(path, env, "/admin/agent-config?operation="+operation, req)
}

func runRecovery(args []string, path, env string, out io.Writer) error {
	fs := flag.NewFlagSet("channel recover", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var req application.RecoveryRequest
	fs.StringVar(&req.App, "app", "", "")
	fs.StringVar(&req.Channel, "channel", "", "")
	fs.StringVar(&req.ExpectedRun, "expected-run", "", "")
	fs.BoolVar(&req.ConfirmStopped, "confirm-stopped", false, "")
	fs.BoolVar(&req.ConfirmEffectsReviewed, "confirm-effects-reviewed", false, "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || req.App == "" || req.Channel == "" || req.ExpectedRun == "" || !req.ConfirmStopped || !req.ConfirmEffectsReviewed {
		return errors.New("recovery_identity_and_acknowledgements_required")
	}
	raw, err := localControl(path, env, "/admin/channel/recover", req)
	if err != nil {
		return err
	}
	_, err = out.Write(raw)
	return err
}

func localControl(path, env, endpoint string, req any) ([]byte, error) {
	c, e := config.Load(path, env)
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(req)
	if e != nil {
		return nil, e
	}
	request, e := http.NewRequest(http.MethodPost, c.Endpoint()+endpoint, bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+application.MaintenanceToken(c.Database.Password))
	response, e := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if e != nil {
		return nil, errors.New("agent_config_service_unavailable")
	}
	defer response.Body.Close()
	body, e := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if e != nil {
		return nil, e
	}
	if response.StatusCode != http.StatusOK {
		var result struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &result) != nil || result.Error == "" {
			return nil, errors.New("agent_config_request_failed")
		}
		return nil, fmt.Errorf("%s", result.Error)
	}
	return body, nil
}
