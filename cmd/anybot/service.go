package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/application"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

func controllerRoot(configPath string) (string, error) {
	exe, _ := os.Executable()
	absolute, _ := filepath.Abs(configPath)
	for _, start := range []string{filepath.Dir(exe), filepath.Dir(absolute)} {
		for dir := start; dir != "/" && dir != "."; dir = filepath.Dir(dir) {
			if info, e := os.Stat(filepath.Join(dir, "bot_controller.sh")); e == nil && !info.IsDir() {
				return dir, nil
			}
		}
	}
	return "", errors.New("controller_not_found")
}

func controller(ctx context.Context, path, env, operation string, out io.Writer) error {
	root, err := controllerRoot(path)
	if err != nil {
		return err
	}
	path, _ = filepath.Abs(path)
	env, _ = filepath.Abs(env)
	cmd := exec.CommandContext(ctx, filepath.Join(root, "bot_controller.sh"), operation)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "ANYBOT_CONFIG="+path, "ANYBOT_ENV_FILE="+env)
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return errors.New("controller_operation_failed")
	}
	return nil
}
func runtimeStatus(ctx context.Context, c config.Config) (application.Status, error) {
	var s application.Status
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint()+"/status", nil)
	res, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return s, errors.New("runtime_unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1024*1024)).Decode(&s) != nil {
		return s, errors.New("runtime_status_invalid")
	}
	return s, nil
}
func maintenance(ctx context.Context, c config.Config, op string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint()+"/admin/restart/"+op, nil)
	req.Header.Set("Authorization", "Bearer "+application.MaintenanceToken(c.Database.Password))
	res, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return errors.New("maintenance_unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return errors.New("maintenance_busy")
	}
	if res.StatusCode != http.StatusNoContent {
		return errors.New("maintenance_failed")
	}
	return nil
}

func serviceCommand(args []string, path, env string, c config.Config, out io.Writer) error {
	operation := args[0]
	emit := func(v any) error { return json.NewEncoder(out).Encode(v) }
	ctx := context.Background()
	if operation == "start" || operation == "stop" {
		if len(args) != 1 {
			return errors.New("unexpected service flags")
		}
		return controller(ctx, path, env, operation, out)
	}
	if operation == "status" {
		if len(args) != 1 {
			return errors.New("unexpected service flags")
		}
		s, e := runtimeStatus(ctx, c)
		if e != nil {
			return e
		}
		return emit(s)
	}
	fs := flag.NewFlagSet("restart", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", "", "")
	delay := fs.Duration("after", time.Minute, "")
	run := fs.String("after-run", "", "")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		return errors.New("invalid restart flags")
	}
	s, err := storage.Open(ctx, c.Database)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.VerifySchema(ctx); err != nil {
		return err
	}
	switch operation {
	case "restart-status":
		r, e := s.Restart(ctx, *id)
		if e != nil {
			return e
		}
		return emit(r)
	case "restart-cancel":
		if *id == "" {
			return errors.New("restart id required")
		}
		ok, e := s.SetRestartState(ctx, *id, "cancelled", "", 0)
		if e != nil {
			return e
		}
		if !ok {
			return errors.New("restart_cannot_cancel")
		}
		r, e := s.Restart(ctx, *id)
		if e != nil {
			return e
		}
		return emit(r)
	case "restart-run":
		if *id == "" {
			return errors.New("restart id required")
		}
		return executeRestart(ctx, s, *id, path, env, c)
	case "restart":
		if *id != "" {
			return errors.New("restart does not accept id")
		}
		status, e := runtimeStatus(ctx, c)
		if e != nil || !status.Ready {
			return errors.New("restart_requires_ready_service")
		}
		r, e := s.CreateRestart(ctx, *delay, *run, status.PID)
		if e != nil {
			return e
		}
		root, e := controllerRoot(path)
		exe, ee := os.Executable()
		if e == nil {
			e = ee
		}
		absolute, _ := filepath.Abs(path)
		absoluteEnv, _ := filepath.Abs(env)
		if e == nil {
			cmd := restartHelperCommand(ctx, root, exe, absolute, absoluteEnv, r.ID)
			if cmd.Run() != nil {
				e = errors.New("independent_restart_helper_failed")
			}
		}
		if e != nil {
			_, _ = s.SetRestartState(ctx, r.ID, "failed", "helper_start_failed", 0)
			return e
		}
		notice := "回复成功送达后开始倒计时；运行中任务将使重启顺延。"
		if *run == "" {
			notice = "已从本次CLI安排时开始倒计时；运行中任务将使重启顺延。"
		}
		return emit(map[string]any{"restart": r, "notice": notice, "helper_unit": "any-workspace-bot-restart-" + r.ID + ".service"})
	default:
		return errors.New("unknown service operation")
	}
}

func restartHelperCommand(ctx context.Context, root, exe, path, env, id string) *exec.Cmd {
	return exec.CommandContext(ctx, "systemd-run", "--user", "--quiet", "--collect", "--unit=any-workspace-bot-restart-"+id, "--property=Type=exec", "--setenv=PATH="+os.Getenv("PATH"), "--working-directory="+root, exe, "--config", path, "--env-file", env, "service", "restart-run", "--id", id)
}

func executeRestart(ctx context.Context, s *storage.Store, id, path, env string, c config.Config) (err error) {
	paused := false
	defer func() {
		if err != nil {
			_, _ = s.SetRestartState(context.Background(), id, "failed", "restart_helper_failed", 0)
		}
		if paused {
			_ = maintenance(context.Background(), c, "resume")
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		r, e := s.Restart(ctx, id)
		if e != nil {
			return e
		}
		switch r.State {
		case "cancelled", "failed", "succeeded":
			return nil
		case "executing":
			return errors.New("restart_execution_requires_review")
		}
		r, e = s.AdvanceRestart(ctx, r)
		if e != nil {
			return e
		}
		if r.NotBefore != nil && !time.Now().Before(*r.NotBefore) && (r.State == "countdown" || r.State == "waiting_idle") {
			status, e := runtimeStatus(ctx, c)
			if e != nil {
				return e
			}
			if status.PID != r.BeforePID {
				return errors.New("restart_process_changed")
			}
			if e = maintenance(ctx, c, "prepare"); e != nil {
				if e.Error() != "maintenance_busy" {
					return e
				}
				if _, e = s.SetRestartState(ctx, id, "waiting_idle", "tasks_active", 0); e != nil {
					return e
				}
			} else {
				paused = true
				claimed, e := s.SetRestartState(ctx, id, "executing", "", 0)
				if e != nil {
					return e
				}
				if !claimed {
					return nil
				}
				if e = controller(ctx, path, env, "restart", io.Discard); e != nil {
					return e
				}
				paused = false
				next, e := runtimeStatus(ctx, c)
				if e != nil || !next.Ready || next.PID == r.BeforePID {
					return errors.New("restart_verification_failed")
				}
				_, e = s.SetRestartState(ctx, id, "succeeded", "", next.PID)
				return e
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
