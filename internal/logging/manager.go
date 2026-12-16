// Package logging provides private, bounded JSON logs with shared rotation and
// output-time credential redaction. Callers attach application/version/event
// metadata with slog; time and process ID are supplied here.
package logging

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var (
	errOptions    = errors.New("logging_invalid_options")
	errInitialize = errors.New("logging_initialize_failed")
	errWrite      = errors.New("logging_write_failed")
	errRotate     = errors.New("logging_rotation_failed")
	errOversized  = errors.New("logging_record_too_large")
	errClosed     = errors.New("logging_closed")
	errClose      = errors.New("logging_close_failed")
)

// Options bounds total files, including the active anybot.log. A record larger
// than MaxBytes fails rather than exceeding the bound or splitting JSON lines.
type Options struct {
	Directory      string
	Level          string
	MaxBytes       int64
	RetentionFiles int
}

type Manager struct {
	writer *rotatingWriter
	logger *slog.Logger
}

// New opens a private log directory and writes JSON to both stdout and disk.
// Errors deliberately exclude paths and underlying OS error strings.
func New(options Options, secrets ...string) (*Manager, error) {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(options.Level)) {
	case "", "info":
		level = slog.LevelInfo
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		return nil, errOptions
	}
	if options.Directory == "" || options.MaxBytes <= 0 || options.RetentionFiles < 1 || options.RetentionFiles > 1000 {
		return nil, errOptions
	}
	if err := os.MkdirAll(options.Directory, 0700); err != nil {
		return nil, errInitialize
	}
	info, err := os.Lstat(options.Directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errInitialize
	}
	if err := os.Chmod(options.Directory, 0700); err != nil {
		return nil, errInitialize
	}
	w := &rotatingWriter{directory: options.Directory, max: options.MaxBytes, retained: options.RetentionFiles, stdout: os.Stdout}
	if err := w.prune(); err != nil {
		return nil, errInitialize
	}
	if err := w.open(); err != nil {
		return nil, errInitialize
	}
	filter := &redactionState{}
	filter.add(secrets...)
	w.filter = filter
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: safeAttr})
	return &Manager{writer: w, logger: slog.New(handler).With("pid", os.Getpid())}, nil
}

func (m *Manager) Logger() *slog.Logger { return m.logger }

// AddSecrets affects existing derived loggers on their next Handle call.
func (m *Manager) AddSecrets(secrets ...string) { m.writer.filter.add(secrets...) }

// SecretValues supplies the same explicit values to model-output filtering.
func (m *Manager) SecretValues() []string {
	f := m.writer.filter
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]string(nil), f.secrets...)
}

// Healthy is false after any write/rotation failure or after closing. Failures
// are sticky; a later successful write cannot hide earlier lost log output.
func (m *Manager) Healthy() bool {
	m.writer.mu.Lock()
	defer m.writer.mu.Unlock()
	return !m.writer.closed && m.writer.failure == nil
}

// Close is idempotent and reports any earlier logging failure as a safe code.
func (m *Manager) Close() error {
	w := m.writer
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return w.failure
	}
	w.closed = true
	if w.file != nil {
		if err := w.file.Sync(); err != nil {
			w.fail(errClose)
		}
		if err := w.file.Close(); err != nil {
			w.fail(errClose)
		}
		w.file = nil
	}
	return w.failure
}

// Every handler and its WithAttrs/WithGroup descendants hold this same writer.
// No derived handler retains an *os.File that can become stale on rotation.
type rotatingWriter struct {
	mu        sync.Mutex
	directory string
	max       int64
	retained  int
	stdout    io.Writer
	file      *os.File
	size      int64
	closed    bool
	failure   error
	filter    *redactionState
}

func (w *rotatingWriter) fail(err error) {
	if w.failure == nil {
		w.failure = err
	}
}
func (w *rotatingWriter) path(n int) string {
	name := "anybot.log"
	if n > 0 {
		name += "." + strconv.Itoa(n)
	}
	return filepath.Join(w.directory, name)
}

func (w *rotatingWriter) open() error {
	path := w.path(0)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errInitialize
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errInitialize
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return errInitialize
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return errInitialize
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return errInitialize
	}
	w.file, w.size = f, info.Size()
	return nil
}

func (w *rotatingWriter) prune() error {
	entries, err := os.ReadDir(w.directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := strings.TrimPrefix(entry.Name(), "anybot.log.")
		if name == entry.Name() {
			continue
		}
		n, err := strconv.Atoi(name)
		if err != nil || n < 1 || strconv.Itoa(n) != name {
			continue
		}
		path := filepath.Join(w.directory, entry.Name())
		if n < w.retained {
			// This is our trusted local log directory. A normal type check
			// still rejects a static FIFO without opening it and blocking.
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				return errInitialize
			}
			if err := os.Chmod(path, 0600); err != nil {
				return err
			}
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

func (w *rotatingWriter) rotate() error {
	if w.file != nil {
		err := w.file.Close()
		w.file = nil
		if err != nil {
			return errRotate
		}
	}
	if w.retained == 1 {
		if err := os.Remove(w.path(0)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errRotate
		}
	} else {
		if err := os.Remove(w.path(w.retained - 1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errRotate
		}
		for n := w.retained - 2; n >= 1; n-- {
			if err := os.Rename(w.path(n), w.path(n+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errRotate
			}
		}
		if err := os.Rename(w.path(0), w.path(1)); err != nil {
			return errRotate
		}
	}
	if err := w.open(); err != nil {
		return errRotate
	}
	return nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		w.fail(errClosed)
		return 0, errClosed
	}
	inputSize := len(p)
	p = w.filter.redactJSON(p)
	var current error
	if n, err := w.stdout.Write(p); err != nil || n != len(p) {
		w.fail(errWrite)
		current = errWrite
	}
	if int64(len(p)) > w.max {
		w.fail(errOversized)
		return 0, errOversized
	}
	if w.file == nil {
		w.fail(errWrite)
		return 0, errWrite
	}
	if w.size > w.max-int64(len(p)) {
		if err := w.rotate(); err != nil {
			w.fail(errRotate)
			return 0, errRotate
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	if err != nil || n != len(p) {
		w.fail(errWrite)
		return n, errWrite
	}
	return inputSize, current
}
