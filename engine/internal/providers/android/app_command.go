package android

import (
	"context"
	_ "embed"
	"errors"
	"regexp"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

//go:embed assets/app-command.sh
var appCommandScript []byte

func appCommandPath(record contracts.PreparationRecord) (string, error) {
	preparation := record.PreparationID
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(preparation) {
		return "", errors.New("ANDROID_APP_COMMAND_BINDING_REQUIRED")
	}
	return "/data/local/tmp/vilox-app-command-" + preparation + ".sh", nil
}

func (p *Provider) prepareAppCommand(ctx context.Context, record contracts.PreparationRecord, index int, transport *lifecycleTransport) (providers.PreparationResult, error) {
	path, err := appCommandPath(record)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	script := "set -eu; umask 077; cat > " + shellWord(path+".tmp") + "; chmod 700 " + shellWord(path+".tmp") + "; mv " + shellWord(path+".tmp") + " " + shellWord(path) + "; printf 'app-command-ready\\n'"
	out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "shell", script}, Stdin: appCommandScript})
	if err != nil || string(out) != "app-command-ready\n" {
		return providers.PreparationResult{}, errors.New("ANDROID_APP_COMMAND_PREPARATION_UNCONFIRMED")
	}
	return providers.PreparationResult{Resources: providers.FinishedResources(record, index, "android-app-command:"+record.PreparationID, true)}, nil
}

func (p *Provider) closeAppCommand(ctx context.Context, record contracts.PreparationRecord) (string, error) {
	path, err := appCommandPath(record)
	if err != nil {
		return "", err
	}
	// Only this preparation's script; it is removed after its native process.
	transport, err := p.preparationTransport(record)
	if err != nil {
		return "", err
	}
	transport.boot = ""
	if err = transport.verify(ctx); err != nil {
		transport, err = p.pinTransport(ctx, record.BaseDevice, "")
	}
	if err != nil {
		return "", err
	}
	out, err := transport.shell(ctx, []string{"rm", "-f", path, path + ".tmp"})
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return "", errors.New("ANDROID_APP_COMMAND_CLOSURE_UNCONFIRMED")
	}
	return "android-app-command-removed:" + record.PreparationID, nil
}
