package android

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) startNativeProducer(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	user := providers.BindingString(r, "androidUserId")
	if !canonicalDecimal(user, 32, false) {
		return errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	command := "exec am instrument --user " + shellWord(user) + " -e androidUserId " + shellWord(user) + " -w -r dev.vilox.mobile/.ViloxInstrumentation"
	return p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-t", transport.id, "shell", command})
}
