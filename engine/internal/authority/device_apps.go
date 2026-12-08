package authority

import (
	"context"
	"errors"
	"os"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

type AppResult struct {
	DeviceID string `json:"deviceId"`
	AppID    string `json:"appId,omitempty"`
	Action   string `json:"action"`
}

func (a *Authority) ListApps(ctx context.Context, id string) (contracts.AppInventory, error) {
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return contracts.AppInventory{}, err
	}
	manager, ok := a.providers[device.Platform].(providers.AppManager)
	if !ok {
		return contracts.AppInventory{}, errors.New("APP_MANAGEMENT_UNSUPPORTED")
	}
	return manager.Apps(ctx, device)
}

func (a *Authority) RunApp(ctx context.Context, id, action, appID, path string) (AppResult, error) {
	release, err := a.holdDevice(id, "studio")
	if err != nil {
		return AppResult{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return AppResult{}, err
	}
	manager, ok := a.providers[device.Platform].(providers.AppManager)
	if !ok {
		return AppResult{}, errors.New("APP_MANAGEMENT_UNSUPPORTED")
	}
	request := providers.AppRequest{Action: action, AppID: appID, Artifact: path}
	if action == "stop" {
		request.Action = "terminate"
	}
	if action == "install" && request.AppID == "" {
		request.AppID, err = manager.AppArtifactIdentity(ctx, device, path)
		if err != nil {
			return AppResult{}, err
		}
	}
	if err = manager.ExecuteApp(ctx, device, request, appCommands{}); err != nil {
		return AppResult{}, err
	}
	return AppResult{DeviceID: device.DeviceID, AppID: request.AppID, Action: request.Action}, nil
}

type appCommands struct{}

func (appCommands) Run(ctx context.Context, command providers.Command) ([]byte, error) {
	return providers.Run(ctx, command)
}

func (appCommands) RunFile(ctx context.Context, command providers.Command, path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	command.Stdin = data
	return providers.Run(ctx, command)
}
