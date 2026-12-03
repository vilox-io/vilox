package appsource

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"dev.vilox/engine/internal/providers"
)

type runner struct {
	spec Spec
}

func (runner) Run(ctx context.Context, command providers.Command) ([]byte, error) {
	return providers.Run(ctx, command)
}

func (runner) RunFile(ctx context.Context, command providers.Command, path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("APP_SOURCE_INPUT_FILE_INVALID")
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	command.Stdin = data
	return providers.Run(ctx, command)
}

func (r runner) InstallationOwner() providers.AppInstallationOwner {
	return providers.AppInstallationOwner{
		SourceID:    r.spec.SourceID,
		OperationID: r.spec.OperationID,
		WorkspaceID: r.spec.WorkspaceID,
		RequestHash: r.spec.RequestHash,
		Deadline:    r.spec.Deadline,
	}
}

func (runner) CheckpointInstallation(providers.AppInstallationCheckpoint) error {
	return nil
}
