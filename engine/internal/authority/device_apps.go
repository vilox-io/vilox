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

type AppLaunch struct {
	Arguments   map[string]string
	AbilityName string
}

type AppLaunchDialogWatch func(context.Context, contracts.Device, providers.Provider)

type appLaunchDialogWatchKey struct{}

func WithAppLaunchDialogWatch(ctx context.Context, watch AppLaunchDialogWatch) context.Context {
	return context.WithValue(ctx, appLaunchDialogWatchKey{}, watch)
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
	return a.runApp(ctx, id, action, appID, path, AppLaunch{})
}

func (a *Authority) LaunchApp(ctx context.Context, id, appID string, launch AppLaunch) (AppResult, error) {
	return a.runApp(ctx, id, "launch", appID, "", launch)
}

func (a *Authority) runApp(ctx context.Context, id, action, appID, path string, launch AppLaunch) (AppResult, error) {
	release, err := a.holdDevice(id, "studio")
	if err != nil {
		return AppResult{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return AppResult{}, err
	}
	if action == "launch" {
		if watch, ok := ctx.Value(appLaunchDialogWatchKey{}).(AppLaunchDialogWatch); ok && watch != nil {
			watch(ctx, device, a.providers[device.Platform])
		}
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
	// Extra launch parameters travel through the prepared executor so they
	// reach the runner and its active App memory stays aligned. Plain iOS
	// launches keep the existing activate lifecycle.
	nativeLaunch := request.Action == "launch" && (len(launch.Arguments) > 0 || launch.AbilityName != "")
	nativeOperation := ""
	if nativeLaunch {
		nativeOperation = "launch"
	} else if request.Action == "launch" && device.Platform == "ios" && device.SessionID != "" {
		nativeOperation = "activate"
	}
	if nativeOperation != "" {
		sequence, seqErr := a.NextNativeSequence(device.DeviceID)
		if seqErr != nil {
			if a.runnerDeathEvidence(device, seqErr) {
				return AppResult{}, a.recoverDeadRunner(ctx, device, seqErr)
			}
			return AppResult{}, seqErr
		}
		params := map[string]any{"app": request.AppID}
		if nativeLaunch {
			if len(launch.Arguments) > 0 {
				params["arguments"] = launch.Arguments
			}
			if launch.AbilityName != "" {
				params["abilityName"] = launch.AbilityName
			}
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
			Operation:       nativeOperation,
			Params:          params,
			TimeoutMs:       int64((15 * time.Second).Milliseconds()),
		})
		if execErr != nil {
			// A launch that never reached the runner is recoverable: rebuild
			// once under this operation's own lease and report the input as
			// not executed. A launch whose bytes went out keeps its honest
			// unknown outcome; nothing is replayed either way.
			if a.runnerDeathEvidence(device, execErr) && transportUnwritten(execErr) {
				return AppResult{}, a.recoverDeadRunner(ctx, device, execErr)
			}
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
	manager, ok := a.providers[device.Platform].(providers.AppManager)
	if !ok {
		return AppResult{}, errors.New("APP_MANAGEMENT_UNSUPPORTED")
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
