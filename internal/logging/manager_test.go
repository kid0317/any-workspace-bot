package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func managerForTest(t *testing.T, max int64, retained int) (*Manager, *bytes.Buffer) {
	t.Helper()
	m, err := New(Options{Directory: t.TempDir(), Level: "debug", MaxBytes: max, RetentionFiles: retained})
	if err != nil {
		t.Fatal(err)
	}
	buf := new(bytes.Buffer)
	m.writer.stdout = buf
	t.Cleanup(func() { _ = m.Close() })
	return m, buf
}

func TestJSONKeepsSimpleFieldsAndRedactsLateSecretsForDerivedLoggers(t *testing.T) {
	m, stdout := managerForTest(t, 65536, 3)
	quotedSecret := "fixture\"with\\slash"
	derived := m.Logger().With("persistent", "registered-later", "quoted", quotedSecret).WithGroup("event").With("public", "kept")
	m.AddSecrets("registered-later", "known-value", quotedSecret, "1", "")
	derived.Info("received known-value", "token", "not-registered", "count", 1,
		"details", map[string]any{"public": "do-not-serialize", "api_key": "unregistered-key"},
		"object", struct{ Public string }{Public: "do-not-serialize"},
		"safe", slog.GroupValue(slog.String("password", "private"), slog.String("note", "known-value")))
	m.Logger().WithGroup("credentials").Info("connection", "value", "unregistered-secret")
	m.Logger().Info("database ready", "dsn", "unregistered-dsn")
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(m.writer.directory, "anybot.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(file, stdout.Bytes()) {
		t.Fatal("stdout and file differ")
	}
	for _, forbidden := range []string{"registered-later", "known-value", "not-registered", "unregistered-key", "do-not-serialize", "unregistered-secret", "unregistered-dsn", "\"password\"", "\"api_key\""} {
		if bytes.Contains(file, []byte(forbidden)) {
			t.Fatalf("unredacted fixture: %s", forbidden)
		}
	}
	lines := bytes.Split(bytes.TrimSpace(file), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("lines=%d", len(lines))
	}
	var first map[string]any
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	event := first["event"].(map[string]any)
	if event["public"] != "kept" {
		t.Fatal("lost safe grouped attrs")
	}
	if event["details"] != "[unsupported]" || event["object"] != "[unsupported]" {
		t.Fatal("arbitrary objects must not be serialized")
	}
	if first["quoted"] != "[REDACTED]" {
		t.Fatal("escaped known credential was not redacted")
	}
	if event["count"] != float64(1) {
		t.Fatal("secret replacement changed numeric fields")
	}
	if first["time"] == nil || first["pid"] == nil {
		t.Fatal("missing time/process metadata")
	}
	if first["level"] != "INFO" {
		t.Fatalf("standard slog level lost: %v", first["level"])
	}
}

func TestConcurrentDerivedLoggersSurviveRotationAndRetention(t *testing.T) {
	m, stdout := managerForTest(t, 600, 4)
	derived := m.Logger().With("component", "observer").WithGroup("connection")
	var wg sync.WaitGroup
	for worker := 0; worker < 5; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				derived.Info("event", "worker", worker, "sequence", i)
				m.AddSecrets("shared-fixture-secret")
			}
		}(worker)
	}
	wg.Wait()
	derived.Info("last-observation", "marker", "last-retained")
	if !m.Healthy() {
		t.Fatal("healthy writes marked failed")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(stdout.Bytes(), []byte("\n")); got != 201 {
		t.Fatalf("stdout records=%d", got)
	}
	files, err := filepath.Glob(filepath.Join(m.writer.directory, "anybot.log*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Fatalf("retained files=%d", len(files))
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > 600 {
			t.Fatalf("unbounded log: %d", len(raw))
		}
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			if !json.Valid(line) {
				t.Fatal("corrupt JSON after rotation")
			}
		}
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("public log permissions")
		}
	}
	active, _ := os.ReadFile(filepath.Join(m.writer.directory, "anybot.log"))
	if !bytes.Contains(active, []byte("last-retained")) {
		t.Fatal("derived handler wrote to stale rotated file")
	}
}

func TestLoggingFailuresAreLatchedAndSafe(t *testing.T) {
	m, _ := managerForTest(t, 4096, 2)
	if err := m.writer.file.Close(); err != nil {
		t.Fatal(err)
	}
	m.Logger().Info("test write failure")
	if m.Healthy() {
		t.Fatal("write failure hidden")
	}
	if err := m.Close(); err == nil || strings.Contains(err.Error(), m.writer.directory) {
		t.Fatalf("unsafe/missing failure: %v", err)
	}
	if err := m.Close(); err == nil {
		t.Fatal("failure lost on repeated close")
	}
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("secret-bearing OS error") }

func TestStdoutFailureAndOversizedRecordsAreVisible(t *testing.T) {
	m, _ := managerForTest(t, 4096, 1)
	m.writer.stdout = failedWriter{}
	m.Logger().Info("observation")
	if m.Healthy() {
		t.Fatal("stdout failure hidden")
	}
	if err := m.Close(); err == nil || strings.Contains(err.Error(), "secret-bearing") {
		t.Fatal("unsafe error")
	}
	large, _ := managerForTest(t, 256, 1)
	large.writer.stdout = io.Discard
	large.Logger().Info(strings.Repeat("x", 1024))
	if large.Healthy() {
		t.Fatal("oversized record silently exceeded bound")
	}
	info, err := os.Stat(filepath.Join(large.writer.directory, "anybot.log"))
	if err != nil || info.Size() > 256 {
		t.Fatal("oversized file")
	}
}

func TestInitializationOptionsAndPermissions(t *testing.T) {
	for _, opts := range []Options{{}, {Directory: t.TempDir(), Level: "verbose", MaxBytes: 1000, RetentionFiles: 1}, {Directory: t.TempDir(), MaxBytes: 0, RetentionFiles: 1}, {Directory: t.TempDir(), MaxBytes: 1000, RetentionFiles: 0}} {
		if _, err := New(opts); err == nil {
			t.Fatal("invalid options accepted")
		}
	}
	path := filepath.Join(t.TempDir(), "credential-path-value")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Directory: path, MaxBytes: 1000, RetentionFiles: 1}); err == nil || strings.Contains(err.Error(), path) {
		t.Fatal("unsafe/missing initialization failure")
	}
	m, _ := managerForTest(t, 1000, 1)
	info, err := os.Stat(m.writer.directory)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("public log directory")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m.Logger().Info("after close")
	if m.Healthy() {
		t.Fatal("closed writer reported healthy")
	}
}

func TestRotationFailureDoesNotClaimHealthyOrRemoveUnrelatedFiles(t *testing.T) {
	m, _ := managerForTest(t, 256, 2)
	unrelated := filepath.Join(m.writer.directory, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(m.writer.directory, "anybot.log.1")
	if err := os.Mkdir(archive, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archive, "keep"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		m.Logger().Info("rotation fixture", "sequence", i)
	}
	if m.Healthy() {
		t.Fatal("rotation failure hidden")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("removed unrelated file")
	}
}

func TestReopenTightensRetainedFilePermissionsAndPrunesOlderArchives(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"anybot.log", "anybot.log.1", "anybot.log.2", "anybot.log.99"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(Options{Directory: dir, MaxBytes: 1024, RetentionFiles: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, name := range []string{"anybot.log", "anybot.log.1"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("retained file not private: %s", name)
		}
	}
	for _, name := range []string{"anybot.log.2", "anybot.log.99"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("old archive not pruned")
		}
	}
}

func TestInitializationRejectsRetainedFIFO(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "anybot.log.1")
	if err := syscall.Mkfifo(archive, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		m, err := New(Options{Directory: dir, MaxBytes: 1024, RetentionFiles: 2})
		if m != nil {
			_ = m.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO archive accepted")
		}
	case <-time.After(250 * time.Millisecond):
		// Release only this test's FIFO if the old blocking bug returns.
		fd, err := syscall.Open(archive, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.Close(fd)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("FIFO cleanup blocked")
		}
		t.Fatal("initialization blocked on retained FIFO")
	}
}
