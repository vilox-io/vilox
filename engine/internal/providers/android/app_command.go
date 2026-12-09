package android

import (
	"context"
	_ "embed"
	"errors"
	"regexp"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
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

func (p *Provider) prepareAppCommand(ctx context.Context, record contracts.PreparationRecord, transport *lifecycleTransport) error {
	path, err := appCommandPath(record)
	if err != nil {
		return err
	}
	script := "set -eu; umask 077; cat > " + shellWord(path+".tmp") + "; chmod 700 " + shellWord(path+".tmp") + "; mv " + shellWord(path+".tmp") + " " + shellWord(path) + "; printf 'app-command-ready\\n'"
	id, err := transport.currentID(ctx)
	if err != nil {
		return err
	}
	out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", id, "shell", script}, Stdin: appCommandScript})
	if err != nil {
		return err
	}
	if string(out) != "app-command-ready\n" {
		return errors.New("unexpected Android app-command response")
	}
	return nil
}
