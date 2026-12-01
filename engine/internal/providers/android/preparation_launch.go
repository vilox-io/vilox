package android

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) startNativeProducer(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	boot := providers.BindingString(r, "androidNativeBootIdentity")
	if !bootUUID.MatchString(boot) {
		return errors.New("ANDROID_NATIVE_LAUNCH_BOOT_REQUIRED")
	}
	transport.boot = boot
	if err := transport.verify(ctx); err != nil {
		return err
	}
	user := providers.BindingString(r, "androidUserId")
	if !canonicalDecimal(user, 32, false) {
		return errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	command := "exec am instrument --user " + shellWord(user) + " -e androidUserId " + shellWord(user) + " -w -r dev.vilox.mobile/.ViloxInstrumentation"
	return p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-t", transport.id, "shell", command})
}

func (p *Provider) verifyNativeReadScope(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	if err := transport.verify(ctx); err != nil {
		return err
	}
	if user, err := p.currentUser(ctx, transport); err != nil || user != providers.BindingString(r, "androidUserId") {
		return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
