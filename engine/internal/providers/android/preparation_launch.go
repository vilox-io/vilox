package android

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) startNativeProducer(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	user := providers.BindingString(r, "androidUserId")
	if !canonicalDecimal(user, 32, false) {
		return errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	// The instrumentation runs inside the executor package's own process.
	// Starting a second instance against a wedged one is not deterministic:
	// the queued instance may never acquire its UiAutomation. A reprepare
	// therefore ends the package first — fresh prepares find nothing running
	// and this is a no-op, while recovery provably clears the dead listener's
	// process before the replacement starts.
	if err := p.stopExecutorPackage(ctx, transport, user); err != nil {
		return err
	}
	command := "exec am instrument --user " + shellWord(user) + " -e androidUserId " + shellWord(user) + " -w -r dev.vilox.mobile/.ViloxInstrumentation"
	id, err := transport.currentID(ctx)
	if err != nil {
		return err
	}
	return p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-t", id, "shell", command})
}

func (p *Provider) stopExecutorPackage(ctx context.Context, transport *lifecycleTransport, user string) error {
	out, err := transport.shell(ctx, []string{"am", "force-stop", "--user", user, "dev.vilox.mobile"})
	if err != nil {
		return err
	}
	if text := strings.TrimSpace(string(out)); text != "" && !strings.HasPrefix(text, "Success") {
		return errors.New("ANDROID_EXECUTOR_STOP_FAILED: " + text)
	}
	return nil
}
