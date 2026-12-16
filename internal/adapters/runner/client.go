// Package runner owns local SDK processes and their stdio transport.
package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Frame struct {
	Generation string          `json:"process_generation,omitempty"`
	ID         json.RawMessage `json:"id,omitempty"`
	Method     string          `json:"method,omitempty"`
	Params     json.RawMessage `json:"params,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      json.RawMessage `json:"error,omitempty"`
	Event      string          `json:"event,omitempty"`
	RunID      string          `json:"run_id,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
}

func Environment(parent []string, extra map[string]string) []string {
	allowed := map[string]bool{"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "LANG": true, "LC_ALL": true, "TMPDIR": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true}
	var result []string
	for _, v := range parent {
		k, _, ok := strings.Cut(v, "=")
		if ok && allowed[k] {
			if _, override := extra[k]; !override {
				result = append(result, v)
			}
		}
	}
	for k, v := range extra {
		result = append(result, k+"="+v)
	}
	return result
}

type Client struct {
	cmd            *exec.Cmd
	input          io.WriteCloser
	output         io.ReadCloser
	writer         chan struct{}
	mu             sync.Mutex
	pending        map[string]chan Frame
	events         chan Frame
	readDone, done chan struct{}
	next           int64
	closed         bool
	writeFailed    bool
	closeOnce      sync.Once
	children       map[int]string
}

func Start(command, env []string, cwd string) (*Client, error) {
	if len(command) == 0 {
		return nil, errors.New("runner_command_missing")
	}
	c := &Client{writer: make(chan struct{}, 1), pending: map[string]chan Frame{}, events: make(chan Frame, 256), readDone: make(chan struct{}), done: make(chan struct{}), children: map[int]string{}}
	c.cmd = exec.Command(command[0], command[1:]...)
	c.cmd.Env = env
	c.cmd.Dir = cwd
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var err error
	c.input, err = c.cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("runner_pipe_failed")
	}
	// Own the read end: Wait must not close it before buffered terminal frames are consumed.
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, errors.New("runner_pipe_failed")
	}
	c.output = rd
	c.cmd.Stdout = wr
	c.cmd.Stderr = io.Discard
	if err = c.cmd.Start(); err != nil {
		rd.Close()
		wr.Close()
		c.input.Close()
		return nil, errors.New("runner_start_failed")
	}
	wr.Close()
	c.children[c.cmd.Process.Pid] = processIdentity(c.cmd.Process.Pid)
	go c.read()
	go func() { _ = c.cmd.Wait(); close(c.done) }()
	return c, nil
}

func (c *Client) PID() int              { return c.cmd.Process.Pid }
func (c *Client) Events() <-chan Frame  { return c.events }
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) read() {
	defer close(c.readDone)
	defer close(c.events)
	reader := bufio.NewReader(c.output)
	for {
		raw, err := reader.ReadBytes('\n')
		if err != nil {
			break
		}
		var f Frame
		if json.Unmarshal(raw, &f) != nil {
			break
		}
		if len(f.ID) > 0 && f.Method == "" {
			c.mu.Lock()
			p := c.pending[string(f.ID)]
			delete(c.pending, string(f.ID))
			c.mu.Unlock()
			if p != nil {
				p <- f
			}
			continue
		}
		select {
		case c.events <- f:
		default:
			goto closed
		}
	}
closed:
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}
func (c *Client) Send(f Frame) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.send(ctx, f)
}

func (c *Client) send(ctx context.Context, f Frame) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return errors.New("runner_frame_invalid")
	}
	select {
	case c.writer <- struct{}{}:
		defer func() { <-c.writer }()
	case <-ctx.Done():
		return errors.New("runner_call_timeout")
	case <-c.readDone:
		return errors.New("runner_closed")
	}
	if ctx.Err() != nil {
		return errors.New("runner_call_timeout")
	}
	c.mu.Lock()
	closed, failed := c.closed, c.writeFailed
	c.mu.Unlock()
	if failed {
		return errors.New("runner_write_unconfirmed")
	}
	if closed {
		return errors.New("runner_closed")
	}
	pipe, ok := c.input.(*os.File)
	if !ok {
		return errors.New("runner_pipe_deadline_unavailable")
	}
	deadline := time.Now().Add(30 * time.Second)
	if at, ok := ctx.Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	if err := pipe.SetWriteDeadline(deadline); err != nil {
		return errors.New("runner_pipe_deadline_unavailable")
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = pipe.SetWriteDeadline(time.Now()); close(cancelled) })
	frame := append(raw, '\n')
	n, err := pipe.Write(frame)
	if !stop() {
		<-cancelled
	}
	_ = pipe.SetWriteDeadline(time.Time{})
	if err != nil || n != len(frame) {
		// A partial NDJSON frame cannot be followed by another request. Keep
		// reading existing replies, but never replay or kill the shared process.
		if n > 0 {
			c.mu.Lock()
			c.writeFailed = true
			c.mu.Unlock()
		}
		if ctx.Err() != nil {
			return errors.New("runner_call_timeout")
		}
		return errors.New("runner_write_failed")
	}
	return nil
}
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("runner_closed")
	}
	c.next++
	id := json.RawMessage(strconv.FormatInt(c.next, 10))
	ch := make(chan Frame, 1)
	c.pending[string(id)] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, string(id)); c.mu.Unlock() }()
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, errors.New("runner_params_invalid")
	}
	if err = c.send(ctx, Frame{ID: id, Method: method, Params: raw}); err != nil {
		return nil, err
	}
	select {
	case f := <-ch:
		if len(f.Error) > 0 && string(f.Error) != "null" {
			var e struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(f.Error, &e) == nil && regexp.MustCompile(`^[a-z_]+$`).MatchString(e.Code) {
				return nil, errors.New(e.Code)
			}
			return nil, errors.New("runner_rpc_failed")
		}
		return f.Result, nil
	case <-c.readDone:
		return nil, errors.New("runner_closed")
	case <-ctx.Done():
		return nil, errors.New("runner_call_timeout")
	}
}

func processIdentity(pid int) string {
	if runtime.GOOS == "darwin" {
		raw, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=,lstart=").Output()
		fields := strings.Fields(string(raw))
		if err != nil || len(fields) < 2 || strings.HasPrefix(fields[0], "Z") {
			return ""
		}
		return strings.Join(fields[1:], " ")
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return ""
	}
	end := strings.LastIndexByte(string(raw), ')')
	if end < 0 {
		return ""
	}
	fields := strings.Fields(string(raw)[end+1:])
	if len(fields) < 20 || fields[0] == "Z" {
		return ""
	}
	return fields[19]
}

// RecordChildren captures actual owned descendants while the native runtime is alive.
func (c *Client) RecordChildren() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runtime.GOOS == "darwin" {
		raw, err := exec.Command("ps", "-axo", "pid=,ppid=,stat=,lstart=").Output()
		if err != nil {
			return
		}
		lines := strings.Split(string(raw), "\n")
		for pass := 0; pass < 4; pass++ {
			for _, line := range lines {
				fields := strings.Fields(line)
				if len(fields) < 8 || strings.HasPrefix(fields[2], "Z") {
					continue
				}
				pid, e1 := strconv.Atoi(fields[0])
				parent, e2 := strconv.Atoi(fields[1])
				if _, owned := c.children[parent]; e1 == nil && e2 == nil && owned {
					c.children[pid] = strings.Join(fields[3:], " ")
				}
			}
		}
		return
	}
	entries, _ := os.ReadDir("/proc")
	for pass := 0; pass < 4; pass++ {
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
			if err != nil {
				continue
			}
			end := strings.LastIndexByte(string(raw), ')')
			if end < 0 {
				continue
			}
			fields := strings.Fields(string(raw)[end+1:])
			if len(fields) < 20 {
				continue
			}
			parent, _ := strconv.Atoi(fields[1])
			if _, owned := c.children[parent]; owned {
				c.children[pid] = fields[19]
			}
		}
	}
}
func (c *Client) Close(ctx context.Context) bool {
	c.closeOnce.Do(func() {
		c.RecordChildren()
		_ = c.input.Close()
		select {
		case <-c.done:
		case <-time.After(150 * time.Millisecond):
			_ = syscall.Kill(-c.PID(), syscall.SIGTERM)
		}
		c.mu.Lock()
		children := make(map[int]string, len(c.children))
		for pid, id := range c.children {
			children[pid] = id
		}
		c.mu.Unlock()
		for pid, id := range children {
			if id != "" && processIdentity(pid) == id {
				_ = syscall.Kill(pid, syscall.SIGTERM)
			}
		}
		select {
		case <-c.done:
		case <-time.After(300 * time.Millisecond):
			_ = syscall.Kill(-c.PID(), syscall.SIGKILL)
		}
		for pid, id := range children {
			if id != "" && processIdentity(pid) == id {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		_ = c.output.Close()
	})
	select {
	case <-c.done:
	case <-ctx.Done():
		return false
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		alive := false
		for pid, id := range c.children {
			if id != "" && processIdentity(pid) == id {
				alive = true
				break
			}
		}
		c.mu.Unlock()
		if !alive {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}
