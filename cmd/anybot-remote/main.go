package main

import (
	"context"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/runtimebridge"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	address := os.Getenv("ANYBOT_REMOTE_ADDR")
	if address == "" {
		fmt.Fprintln(os.Stderr, "ANYBOT_REMOTE_ADDR_required")
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "--health" {
		os.Args[1] = "--version"
	}
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(1)
	}
	launch := runtimebridge.Launch{Args: os.Args[1:], Dir: dir, Env: map[string]string{}}
	for _, key := range []string{"CODEX_HOME", "ANYBOT_PROVIDER_KEY"} {
		if v, ok := os.LookupEnv(key); ok {
			launch.Env[key] = v
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if runtimebridge.Relay(ctx, address, launch, os.Stdin, os.Stdout) != nil {
		fmt.Fprintln(os.Stderr, "runtime_bridge_failed")
		os.Exit(1)
	}
}
