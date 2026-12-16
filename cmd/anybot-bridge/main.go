package main

import (
	"context"
	"flag"
	"github.com/kid0317/any-workspace-bot/internal/runtimebridge"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	address := flag.String("listen", "127.0.0.1:7070", "private TCP listener")
	command := flag.String("command", "codex", "fixed runtime executable")
	flag.Parse()
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		slog.Error("bridge_listen_failed")
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if runtimebridge.Serve(ctx, listener, *command) != nil {
		slog.Error("bridge_stopped")
		os.Exit(1)
	}
}
