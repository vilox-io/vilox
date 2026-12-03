package orchestrator

import (
	"context"
	"errors"
	"path/filepath"
)

func (o *Orchestrator) QualifyCase(ctx context.Context, workspace, original string, devices []string) (string, error) {
	if len(devices) == 0 {
		return "", errors.New("CASE_QUALIFY_DEVICES_REQUIRED")
	}
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name, err := normalizeCasePath(w.Root, original)
	if err != nil {
		return "", err
	}
	if _, err := root.Stat(filepath.FromSlash(name)); err != nil {
		return "", err
	}
	return o.StartFiles(ctx, workspace, RunRequest{
		Cases:   []string{filepath.Join(w.Root, filepath.FromSlash(name))},
		Devices: append([]string{}, devices...),
		Kind:    "qualify", Repeat: 2,
	})
}
