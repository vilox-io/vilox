package main

import (
	"context"
	"dev.vilox/engine/internal/providers/ios/inspectorhelper"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) != 3 || os.Args[1] != "--udid" || os.Args[2] == "" {
		fmt.Fprintln(os.Stderr, "IOS_WEBINSPECTOR_NATIVE_ARGUMENTS_INVALID")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := inspectorhelper.Run(ctx, os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
