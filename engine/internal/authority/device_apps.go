package authority

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox-device"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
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
	target, err := a.LiveDevice(ctx, id)
	if err != nil {
		return AppResult{}, err
	}
	if action == "launch" {
		if watch, ok := ctx.Value(appLaunchDialogWatchKey{}).(AppLaunchDialogWatch); ok && watch != nil {
			watch(ctx, target, a.providers[target.Platform])
		}
	}
	request := providers.AppRequest{Action: action, AppID: appID, Artifact: path}
	if action == "stop" {
		request.Action = "terminate"
	}
	// A direct iPhone install owns the same end-to-end budget as batch
	// installation, including unpacking and validating the IPA.
	if _, bounded := ctx.Deadline(); !bounded && action == "install" && target.Platform == "ios" && target.Kind == "physical" {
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
	} else if request.Action == "launch" && target.Platform == "ios" && target.SessionID != "" {
		nativeOperation = "activate"
	}
	if nativeOperation != "" {
		sequence, seqErr := a.NextNativeSequence(target.DeviceID)
		if seqErr != nil {
			if a.runnerDeathEvidence(target, seqErr) {
				return AppResult{}, a.recoverDeadRunner(ctx, target, seqErr)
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
		reply, execErr := device.LaunchNative(ctx, a.providers[target.Platform], target, nativeOperation, sequence, params)
		if execErr != nil {
			// A launch that never reached the runner is recoverable: rebuild
			// once under this operation's own lease and report the input as
			// not executed. A launch whose bytes went out keeps its honest
			// unknown outcome; nothing is replayed either way.
			if a.runnerDeathEvidence(target, execErr) && transportUnwritten(execErr) {
				return AppResult{}, a.recoverDeadRunner(ctx, target, execErr)
			}
			return AppResult{}, execErr
		}
		if err := device.LaunchResult(reply); err != nil {
			return AppResult{}, err
		}
		return AppResult{DeviceID: target.DeviceID, AppID: request.AppID, Action: request.Action}, nil
	}
	resolvedAppID, err := device.ManageApp(ctx, a.providers[target.Platform], target, request)
	if err != nil {
		return AppResult{}, err
	}
	return AppResult{DeviceID: target.DeviceID, AppID: resolvedAppID, Action: request.Action}, nil
}
