package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, env, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	e := filepath.Join(dir, "env")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e, []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	return p, e
}

const validYAML = `server:
  listen: "127.0.0.1:18080"
database:
  host: 127.0.0.1
  name: any_workspace_bot_dev
  user: anybot
  password_env: ANYBOT_TEST_PASSWORD
logging:
  directory: logs
`

func TestLoadDefaultsRelativePathsAndLiteralEnvironment(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "process-secret")
	p, e := fixture(t, "ANYBOT_TEST_PASSWORD=file-secret\nINERT=$(touch /tmp/anybot-should-not-exist)\n", validYAML)
	c, err := Load(p, e)
	if err != nil {
		t.Fatal(err)
	}
	if c.Database.Password != "process-secret" || c.Runtime.Mode != "db-only" || c.Runtime.ObserveFor != 0 || c.Database.Port != 3306 {
		t.Fatalf("defaults/precedence incorrect")
	}
	if c.Logging.Directory != filepath.Join(filepath.Dir(p), "logs") || c.Endpoint() != "http://127.0.0.1:18080" {
		t.Fatal("path/endpoint incorrect")
	}
	values, err := ReadEnvFile(e)
	if err != nil {
		t.Fatal(err)
	}
	if values["INERT"] != "$(touch /tmp/anybot-should-not-exist)" {
		t.Fatal("environment must remain literal")
	}
	if len(c.Secrets()) == 0 || c.Secrets()[0] != "process-secret" {
		t.Fatal("secret redaction inputs missing")
	}
	if c.Worker.MaxWorkers != 20 || c.Worker.QueueDepth != 64 || c.Streaming.CompanionSegmentDelayMS != 400 || c.Schedule.MaxEnabledTasksPerOwner != 100 || c.Scripts.ShellPath != "/bin/sh" || c.Attachments.MaxResourceBytes != 30_000_000 {
		t.Fatal("legacy practical defaults lost")
	}
}

func TestPracticalRuntimeSettingsAcceptCustomValuesAndRejectInvalid(t *testing.T) {
	for _, bad := range []string{"worker:\n  queue_depth: -1\n", "streaming:\n  companion_segment_delay_ms: 2001\n", "schedule:\n  max_prompt_dispatch_per_tick: -1\n", "scripts:\n  shell_path: relative\n"} {
		p, e := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", validYAML+bad)
		if _, err := Load(p, e); err == nil {
			t.Fatal("invalid runtime parameter accepted", bad)
		}
	}
	p, e := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", validYAML+"worker:\n  queue_depth: 3\nstreaming:\n  companion_segment_delay_ms: 75\nschedule:\n  misfire_grace_seconds: 120\nscripts:\n  max_output_bytes: 80\n")
	c, err := Load(p, e)
	if err != nil || c.Worker.QueueDepth != 3 || c.Streaming.CompanionSegmentDelayMS != 75 || c.Schedule.MisfireGraceSeconds != 120 || c.Scripts.MaxOutputBytes != 80 {
		t.Fatal("custom settings not loaded", err)
	}
}
func TestLoadRejectsInvalidConfigurationWithoutSecretEcho(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "TOP_SECRET")
	for _, body := range []string{strings.Replace(validYAML, "any_workspace_bot_dev", "mysql", 1), strings.Replace(validYAML, "127.0.0.1:18080", "0.0.0.0:18080", 1), validYAML + "runtime:\n  mode: execute\n", validYAML + "runtime:\n  observe_for: -1s\n", validYAML + "typo: TOP_SECRET\n"} {
		p, e := fixture(t, "", body)
		_, err := Load(p, e)
		if err == nil {
			t.Fatal("invalid configuration accepted")
		}
		if strings.Contains(err.Error(), "TOP_SECRET") {
			t.Fatal("secret leaked")
		}
	}
}
func TestEnvironmentFileDoesNotExpandOrExecute(t *testing.T) {
	p, e := fixture(t, "export A='hello world'\nB=\"$A\\n\"\nC=`id`\n", validYAML)
	_ = p
	v, err := ReadEnvFile(e)
	if err != nil {
		t.Fatal(err)
	}
	if v["A"] != "hello world" || v["B"] != "$A\\n" || v["C"] != "`id`" {
		t.Fatal("literal parser changed values")
	}
	if _, ok := os.LookupEnv("C"); ok {
		t.Fatal("parser changed process environment")
	}
	_, bad := fixture(t, "not an assignment\n", validYAML)
	if _, err := ReadEnvFile(bad); err == nil {
		t.Fatal("malformed env accepted")
	}
}
func TestLegacyDatabaseParsingIgnoresUnrelatedFields(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "test-pass")
	p, e := fixture(t, "", strings.Replace(validYAML, "any_workspace_bot_dev", "old_source", 1)+"codex:\n  ignored: true\n")
	d, err := LoadLegacyDatabase(p, e)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "old_source" || d.Password != "test-pass" {
		t.Fatal("legacy db not loaded")
	}
}
func TestObserveDuration(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "x")
	p, e := fixture(t, "", validYAML+"runtime:\n  mode: observe\n  observe_for: 30s\n")
	c, err := Load(p, e)
	if err != nil {
		t.Fatal(err)
	}
	if c.Runtime.ObserveFor != 30*time.Second {
		t.Fatal("duration")
	}
}

func TestScheduleScriptsRequireExplicitEnable(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "x")
	p, e := fixture(t, "", validYAML)
	c, err := Load(p, e)
	if err != nil || c.Schedule.ScriptsEnabled {
		t.Fatalf("scripts default must be disabled: %+v %v", c.Schedule, err)
	}
	p, e = fixture(t, "", validYAML+"schedule:\n  scripts_enabled: true\n")
	c, err = Load(p, e)
	if err != nil || !c.Schedule.ScriptsEnabled {
		t.Fatalf("explicit scripts enable lost: %+v %v", c.Schedule, err)
	}
}

func TestLoadRejectsMalformedTrailingDocument(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", validYAML+"---\n[: invalid\n")
	if _, err := Load(p, e); err == nil {
		t.Fatal("malformed trailing document accepted")
	}
}

func TestLegacyDatabaseRejectsTrailingMalformedDocument(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", strings.Replace(validYAML, "any_workspace_bot_dev", "legacy", 1)+"---\n[: invalid\n")
	if _, err := LoadLegacyDatabase(p, e); err == nil {
		t.Fatal("legacy malformed document accepted")
	}
}
