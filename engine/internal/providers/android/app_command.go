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
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if string(out) != "app-command-ready\n" {
		return providers.PreparationResult{}, errors.New("unexpected Android app-command response")
	}
	return providers.PreparationResult{Resources: providers.FinishedResources(record, index, "android-app-command:"+record.PreparationID, true)}, nil
}

func (p *Provider) closeAppCommand(ctx context.Context, record contracts.PreparationRecord) (string, error) {
	path, err := appCommandPath(record)
	if err != nil {
		return "", err
	}
	transport, err := p.verifiedPreparationTransport(ctx, record)
	if err != nil {
		return "", err
	}
	out, err := transport.shell(ctx, []string{"rm", "-f", path, path + ".tmp"})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(out)) != "" {
		return "", errors.New("Android app-command removal returned output")
	}
	return "android-app-command-removed:" + record.PreparationID, nil
}
