package toolchain

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

const (
	xcodeSelect       = "/usr/bin/xcode-select"
	xcodeRun          = "/usr/bin/xcrun"
	xcodeCLTDeadline  = 20 * time.Minute
	xcodeCLTPollEvery = 2 * time.Second
)

// EnsureXcodeCLT triggers the macOS installer when Command Line Tools are
// absent, then waits for the user's install or cancellation. Polling observes
// the external interaction; it never hides a failed install.
func EnsureXcodeCLT(ctx context.Context) error {
	if xcodeCLTReady(ctx) {
		return nil
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, xcodeCLTDeadline)
	defer cancelWait()
	if err := exec.CommandContext(waitCtx, xcodeSelect, "--install").Run(); err != nil {
		return errors.New("XCODE_CLT_INSTALL_INCOMPLETE: xcode-select --install failed")
	}
	ticker := time.NewTicker(xcodeCLTPollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("XCODE_CLT_INSTALL_INCOMPLETE: install did not complete within %s", xcodeCLTDeadline)
		case <-ticker.C:
			if xcodeCLTReady(waitCtx) {
				return nil
			}
		}
	}
}

func xcodeCLTReady(ctx context.Context) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(checkCtx, xcodeSelect, "-p").Run(); err != nil {
		return false
	}
	return exec.CommandContext(checkCtx, xcodeRun, "--version").Run() == nil
}
