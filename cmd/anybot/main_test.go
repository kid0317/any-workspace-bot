package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/logging"
)

func TestConfigLogFileMatchesActualWriterWithoutOpeningDatabase(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		t.Run(map[bool]string{false: "relative", true: "absolute"}[absolute], func(t *testing.T) {
			d := t.TempDir()
			path := filepath.Join(d, "config.yaml")
			env := filepath.Join(d, "env")
			logDir := "application-logs"
			if absolute {
				logDir = filepath.Join(d, "absolute-logs")
			}
			body := "database:\n  host: 127.0.0.1\n  port: 1\n  name: any_workspace_bot_dev\n  user: fixture\n  password_env: ANYBOT_CLI_PASS\nlogging:\n  directory: " + logDir + "\n"
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(env, []byte("ANYBOT_CLI_PASS=LOG_PATH_SECRET\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var out, errs bytes.Buffer
			if code := run([]string{"--config", path, "--env-file", env, "config", "log-file"}, &out, &errs); code != 0 {
				t.Fatalf("config log-file must not connect to unavailable database: exit %d, %s", code, errs.String())
			}
			cfg, err := config.Load(path, env)
			if err != nil {
				t.Fatal(err)
			}
			writer, err := logging.New(logging.Options{Directory: cfg.Logging.Directory, Level: "info", MaxBytes: 4096, RetentionFiles: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			got := strings.TrimSpace(out.String())
			if !filepath.IsAbs(got) || filepath.Dir(got) != cfg.Logging.Directory || strings.Count(out.String(), "\n") != 1 {
				t.Fatalf("expected only absolute configured active file: %q", out.String())
			}
			if info, err := os.Stat(got); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("output does not identify the actual logging writer's active file: %v", err)
			}
			if strings.Contains(out.String()+errs.String(), "LOG_PATH_SECRET") {
				t.Fatal("secret leaked")
			}
		})
	}
}

func TestConfigEndpointAndSafeErrors(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "config.yaml")
	e := filepath.Join(d, "env")
	os.WriteFile(p, []byte("database:\n  host: 127.0.0.1\n  name: any_workspace_bot_dev\n  user: fixture\n  password_env: ANYBOT_CLI_PASS\n"), 0600)
	os.WriteFile(e, []byte("ANYBOT_CLI_PASS=CLI_SECRET\n"), 0600)
	var out, errs bytes.Buffer
	if code := run([]string{"--config", p, "--env-file", e, "config", "endpoint"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if strings.TrimSpace(out.String()) != "http://127.0.0.1:18080" {
		t.Fatalf("endpoint %q", out.String())
	}
	out.Reset()
	errs.Reset()
	if code := run([]string{"--config", p, "--env-file", e, "config", "unknown"}, &out, &errs); code == 0 {
		t.Fatal("unknown command accepted")
	}
	if strings.Contains(errs.String(), "CLI_SECRET") {
		t.Fatal("secret leaked")
	}
}
func TestMissingConfigDoesNotExposePath(t *testing.T) {
	var out, errs bytes.Buffer
	if run([]string{"--config", "/SECRET/no-file", "config", "endpoint"}, &out, &errs) == 0 {
		t.Fatal("missing config accepted")
	}
	if strings.Contains(errs.String(), "SECRET") {
		t.Fatal("private path echoed")
	}
}

func TestInvalidImportFlagsFailBeforeDatabaseConnection(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "config.yaml")
	e := filepath.Join(d, "env")
	os.WriteFile(p, []byte("database:\n  host: 127.0.0.1\n  port: 1\n  name: any_workspace_bot_dev\n  user: fixture\n  password_env: ANYBOT_CLI_PASS\n"), 0600)
	os.WriteFile(e, []byte("ANYBOT_CLI_PASS=fixture\n"), 0600)
	var out, errs bytes.Buffer
	if run([]string{"--config", p, "--env-file", e, "app", "import-legacy"}, &out, &errs) == 0 {
		t.Fatal("invalid flags accepted")
	}
	if !strings.Contains(errs.String(), "invalid import arguments") {
		t.Fatalf("import validation did not precede DB connection: %s", errs.String())
	}
}
