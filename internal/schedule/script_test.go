package schedule

import (
	"bytes"
	"context"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompleteScriptStreamsFilterKnownSecretAcrossChunks(t *testing.T) {
	var output bytes.Buffer
	w := &filteredScriptWriter{writer: &output, filter: enginegateway.NewSecretFilter("synthetic-private-token")}
	for _, chunk := range []string{"before synthetic-", "private-", "token after\n"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "before [REDACTED] after\n" {
		t.Fatal(got)
	}
}

func TestScriptExecutorUsesWorkspaceAllowlistAndBoundsOutput(t *testing.T) {
	workspace := t.TempDir()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".profile"), []byte("export ANYBOT_SCHEDULE_SECRET=profile-leak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", workspace)
	t.Setenv("ANYBOT_SCHEDULE_SECRET", "must-not-leak")
	executor := ScriptExecutor{Timeout: 5 * time.Second, MaxOutputBytes: 80}
	result, err := executor.Execute(context.Background(), workspace, current.Username, `printf '%s\n' "${ANYBOT_SCHEDULE_SECRET-unset}"; pwd; printf 'abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789'`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Output, "unset\n"+workspace) || !result.Truncated {
		t.Fatalf("output=%q truncated=%v", result.Output, result.Truncated)
	}
	if result.ExitCode != 0 || result.OutputBytes <= int64(len(result.Output)) {
		t.Fatalf("result=%+v", result)
	}
}

func TestScriptExecutorCancellationStopsProcessGroup(t *testing.T) {
	workspace := t.TempDir()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(workspace, "late")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result, err := (ScriptExecutor{Timeout: 10 * time.Second}).Execute(ctx, workspace, current.Username, `(sleep 1; touch late) & wait`)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 124 {
		t.Fatalf("exit=%d", result.ExitCode)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("child process survived cancellation")
	}
}

func TestScriptExecutorRejectsChangedOSIdentity(t *testing.T) {
	_, err := (ScriptExecutor{}).Execute(context.Background(), t.TempDir(), "another-user", "pwd")
	if err == nil {
		t.Fatal("changed OS identity was accepted")
	}
}

func TestScriptKeepsSeparateFullStreamsDespitePreviewLimit(t *testing.T) {
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	r, err := (ScriptExecutor{MaxOutputBytes: 8}).Execute(context.Background(), t.TempDir(), current.Username, "printf 'stdout-complete'; printf 'stderr-complete' >&2; exit 7")
	if err != nil || r.ExitCode != 7 || !r.Truncated {
		t.Fatal(r, err)
	}
	out, e1 := os.ReadFile(r.StdoutPath)
	stderr, e2 := os.ReadFile(r.StderrPath)
	if e1 != nil || e2 != nil || string(out) != "stdout-complete" || string(stderr) != "stderr-complete" || r.StdoutBytes != int64(len(out)) || r.StderrBytes != int64(len(stderr)) {
		t.Fatal("full separate streams lost", r, e1, e2)
	}
}
