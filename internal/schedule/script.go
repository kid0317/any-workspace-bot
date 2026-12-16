package schedule

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type ScriptResult = domain.ScriptResult

type ScriptExecutor struct {
	Timeout        time.Duration
	MaxOutputBytes int64
	ShellPath      string
	OutputRoot     string
	Secrets        func() []string
}

func (e ScriptExecutor) Execute(ctx context.Context, workspace, identity, command string) (ScriptResult, error) {
	current, identityErr := user.Current()
	if strings.TrimSpace(workspace) == "" || strings.TrimSpace(command) == "" || strings.TrimSpace(identity) == "" || identityErr != nil || current.Username != identity {
		return ScriptResult{}, errors.New("schedule_script_invalid")
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = domain.DefaultLongTaskTimeout
	}
	limit := e.MaxOutputBytes
	if limit <= 0 {
		limit = 24 * 1024
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	shell := e.ShellPath
	if shell == "" {
		shell = "/bin/sh"
	}
	root := e.OutputRoot
	if root == "" {
		root = filepath.Join(workspace, "tmp_file", "anybot-script")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	dir, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	stdoutPath, stderrPath := filepath.Join(dir, "stdout.log"), filepath.Join(dir, "stderr.log")
	stdout, err := os.OpenFile(stdoutPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(stderrPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	defer stderr.Close()
	cmd := exec.CommandContext(runCtx, shell, "-c", command)
	cmd.Dir = workspace
	cmd.Env = scriptEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	capture := &boundedCapture{limit: limit}
	var secrets []string
	if e.Secrets != nil {
		secrets = e.Secrets()
	}
	outWriter := &filteredScriptWriter{writer: io.MultiWriter(stdout, capture), filter: enginegateway.NewSecretFilter(secrets...)}
	errWriter := &filteredScriptWriter{writer: io.MultiWriter(stderr, capture), filter: enginegateway.NewSecretFilter(secrets...)}
	cmd.Stdout, cmd.Stderr = outWriter, errWriter
	if err := cmd.Start(); err != nil {
		return ScriptResult{}, errors.New("schedule_script_start_failed")
	}
	err = cmd.Wait()
	if outWriter.Flush() != nil || errWriter.Flush() != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	outInfo, outErr := stdout.Stat()
	errInfo, errErr := stderr.Stat()
	if outErr != nil || errErr != nil {
		return ScriptResult{}, errors.New("script_output_unavailable")
	}
	result := ScriptResult{ExitCode: 0, Output: capture.String(), OutputBytes: capture.Total(), Truncated: capture.Truncated(), StdoutPath: stdoutPath, StderrPath: stderrPath, StdoutBytes: outInfo.Size(), StderrBytes: errInfo.Size()}
	if runCtx.Err() != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		result.ExitCode = 124
		return result, nil
	}
	if exit, ok := err.(*exec.ExitError); ok {
		result.ExitCode = exit.ExitCode()
		return result, nil
	}
	if err != nil {
		return result, errors.New("schedule_script_wait_failed")
	}
	return result, nil
}

type filteredScriptWriter struct {
	writer io.Writer
	filter *enginegateway.SecretFilter
}

func (w *filteredScriptWriter) Write(p []byte) (int, error) {
	_, err := io.WriteString(w.writer, w.filter.Delta(string(p)))
	return len(p), err
}
func (w *filteredScriptWriter) Flush() error {
	_, err := io.WriteString(w.writer, w.filter.Flush())
	return err
}

func scriptEnvironment() []string {
	keys := []string{"PATH", "LANG", "LC_ALL", "HOME"}
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

type boundedCapture struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int64
	total     int64
	truncated bool
}

func (b *boundedCapture) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	remain := b.limit - int64(b.buf.Len())
	if remain <= 0 {
		b.truncated = true
		return len(p), nil
	}
	write := p
	if int64(len(write)) > remain {
		write = write[:remain]
		b.truncated = true
	}
	_, _ = io.Copy(&b.buf, bytes.NewReader(write))
	return len(p), nil
}

func (b *boundedCapture) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
func (b *boundedCapture) Total() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}
func (b *boundedCapture) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
