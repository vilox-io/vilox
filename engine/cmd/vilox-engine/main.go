package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "vilox-engine:", err)
		os.Exit(70)
	}
}

func run() error {
	syscall.Umask(0077)
	if len(os.Args) > 1 && os.Args[1] == "--internal-app-source" {
		return runAppSource(os.Args[2:])
	}
	c, err := parseConfig(os.Args[1:])
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return runEngine(ctx, cancel, c)
}
