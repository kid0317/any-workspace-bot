// Package runtimebridge transports an optional native runtime over private TCP.
// Business receipts, tools, sessions and scheduling stay in the main service.
package runtimebridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type Launch struct {
	Args []string          `json:"args"`
	Dir  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
}

func Serve(ctx context.Context, listener net.Listener, command string) error {
	var connections sync.WaitGroup
	defer connections.Wait()
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		connections.Add(1)
		go func() { defer connections.Done(); serve(ctx, conn, command) }()
	}
}

func serve(ctx context.Context, conn net.Conn, command string) {
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(conn)
	raw, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	var launch Launch
	if json.Unmarshal(raw, &launch) != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	processCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(processCtx, command, launch.Args...)
	cmd.Dir = launch.Dir
	cmd.Env = os.Environ()
	for _, key := range []string{"CODEX_HOME", "ANYBOT_PROVIDER_KEY"} {
		if v, ok := launch.Env[key]; ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return
	}
	cmd.Stderr = os.Stderr
	if cmd.Start() != nil {
		_ = in.Close()
		return
	}
	copyDone := make(chan string, 2)
	go func() { _, _ = io.Copy(in, r); _ = in.Close(); copyDone <- "stdin" }()
	go func() { _, _ = io.Copy(conn, out); copyDone <- "stdout" }()
	first := <-copyDone
	if first == "stdin" && !(len(launch.Args) > 0 && launch.Args[0] == "app-server") {
		// One-shot commands may consume EOF before printing their answer.
		select {
		case <-copyDone:
		case <-processCtx.Done():
		case <-time.After(10 * time.Second):
		}
	}
	cancel()
	_ = cmd.Wait()
}

func Relay(ctx context.Context, address string, launch Launch, input io.Reader, output io.Writer) error {
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return errors.New("runtime_bridge_unavailable")
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if json.NewEncoder(conn).Encode(launch) != nil {
		return errors.New("runtime_bridge_launch_failed")
	}
	go func() {
		_, _ = io.Copy(conn, input)
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	_, err = io.Copy(output, conn)
	if err != nil {
		return errors.New("runtime_bridge_disconnected")
	}
	return nil
}
