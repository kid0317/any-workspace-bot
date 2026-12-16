// Package runlog stores one private, append-only local trajectory per Run.
package runlog

import (
	"bufio"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"io"
	"os"
	"path/filepath"
	"time"
)

type Writer struct {
	file    *os.File
	secrets []string
}

func Path(root, run string) string { return filepath.Join(root, run+".ndjson") }
func Open(root, run string, secrets []string) (*Writer, error) {
	if run == "" || filepath.Base(run) != run || run == "." || run == ".." {
		return nil, errors.New("run_log_identity_invalid")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(Path(root, run), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	return &Writer{file: f, secrets: secrets}, nil
}
func (w *Writer) Append(kind string, value any) error {
	raw, err := json.Marshal(struct {
		At    time.Time `json:"at"`
		Kind  string    `json:"kind"`
		Value any       `json:"value"`
	}{time.Now().UTC(), kind, value})
	if err != nil {
		return err
	}
	raw = enginegateway.SafeHistoryJSON(raw, w.secrets...)
	_, err = w.file.Write(append(raw, '\n'))
	return err
}
func (w *Writer) Close() error { return w.file.Close() }

func Read(root, run string) ([]json.RawMessage, error) {
	if root == "" {
		return nil, nil
	}
	if run == "" || filepath.Base(run) != run || run == "." || run == ".." {
		return nil, errors.New("run_log_identity_invalid")
	}
	f, err := os.Open(Path(root, run))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var entries []json.RawMessage
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		if !json.Valid(line) {
			return nil, errors.New("run_log_invalid")
		}
		entries = append(entries, json.RawMessage(line))
	}
}
