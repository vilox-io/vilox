package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/vilox-io/vilox-device/providers/ios/preview"
)

func init() {
	// CoreMediaIO device discovery and AVFoundation capture require the
	// process OS main thread to drive CFRunLoopGetMain().
	runtime.LockOSThread()
}

func main() {
	checkAuth := flag.Bool("check-auth", false, "check macOS camera authorization status and exit")
	udid := flag.String("udid", "", "target iOS device UDID")
	name := flag.String("name", "", "target CoreDevice display name")
	flag.Parse()

	if *checkAuth {
		if preview.AuthStatus() > 0 {
			os.Exit(0)
		}
		os.Exit(1)
	}
	if *udid == "" {
		fmt.Fprintln(os.Stderr, "IOS_PREVIEW_ARGUMENT_INVALID")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := preview.Run(ctx, *udid, *name); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
