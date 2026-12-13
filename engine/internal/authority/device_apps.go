package authority

import (
	"context"
	"errors"
	"os"
	"time"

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
	// A direct iPhone install owns the same end-to-end budget as batch
	// installation, including unpacking and validating the IPA.
	if _, bounded := ctx.Deadline(); !bounded && action == "install" && device.Platform == "ios" && device.Kind == "physical" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	if action == "install" && request.AppID == "" {
		request.AppID, err = manager.AppArtifactIdentity(ctx, device, path)
		if err != nil {
			return AppResult{}, err
		}
	}
	// A prepared device already has a native execution session driving it:
	// the runner remembers which App it activated last, and observe/act
	// resolve their context from that memory. Launching through the platform
	// channel beside the executor leaves that memory pointing at the wrong
	// App, so every later context read answers for an App the screen is not
	// showing. On a prepared device launch must travel the execution lane
	// (activate preserves a running App and starts a stopped one); the
	// platform manager remains the only lane before preparation exists.
	// Only iOS exposes the activate lifecycle operation over the executor;
	// the other platforms keep their platform launch lane here.
	if request.Action == "launch" && device.Platform == "ios" && device.SessionID != "" {
		sequence, seqErr := a.NextNativeSequence(device.DeviceID)
		if seqErr != nil {
			return AppResult{}, seqErr
		}
		// The execution registry reads its transport deadline from the
		// context, not from the command's TimeoutMs: the runner's budget
		// starts on receipt while the Engine's covers the whole round trip.
		// An API caller's request context carries no deadline, so without
		// this bound the dispatch fails closed before any byte is written.
		execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		reply, execErr := a.providers[device.Platform].Execute(execCtx, device, contracts.NativeCommand{
			ProtocolVersion: contracts.NativeProtocolVersion,
			RequestID:       "app-launch-" + sequence,
			SessionID:       device.SessionID,
			Sequence:        sequence,
			Operation:       "activate",
			Params:          map[string]any{"app": request.AppID},
			TimeoutMs:       int64((15 * time.Second).Milliseconds()),
		})
		if execErr != nil {
			return AppResult{}, execErr
		}
		if reply.Status != "completed" {
			code := reply.Code
			if code == "" {
				code = "NATIVE_LIFECYCLE_FAILED"
			}
			return AppResult{}, errors.New(code)
		}
		return AppResult{DeviceID: device.DeviceID, AppID: request.AppID, Action: request.Action}, nil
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
