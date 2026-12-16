package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
)

// validateAgentApplication checks an explicit logical application target
// against the workspace application mappings. Sessions without a logical
// target keep their existing home-conversation behavior.
func (s *Server) validateAgentApplication(ctx context.Context, workspace string, target agentloop.Target) error {
	if target.WorkspaceID != "" && target.WorkspaceID != workspace {
		return errors.New("AGENT_WORKSPACE_SWITCH_DENIED")
	}
	if target.AppID == "" {
		return nil
	}
	project, err := s.workspace(ctx, workspace)
	if err != nil {
		return err
	}
	targets, found := workspaceApplicationTargets(project, target.AppID)
	if !found {
		return fmt.Errorf("APPLICATION_NOT_FOUND: application %q is not configured in this workspace", target.AppID)
	}
	appPackage, _ := target.App.(string)
	if appPackage == "" {
		return nil
	}
	if target.DeviceID != "" {
		if s.Authority == nil {
			return errors.New("DEVICE_NOT_FOUND")
		}
		device, liveErr := s.Authority.LiveDevice(ctx, target.DeviceID)
		if liveErr != nil {
			return liveErr
		}
		expected := agentApplicationTarget(targets, device.Platform, device.Kind)
		if expected == "" {
			return fmt.Errorf("WORKSPACE_APP_NOT_DECLARED: application %q has no package for %s", target.AppID, agentDeviceScope(device))
		}
		if expected != appPackage {
			return fmt.Errorf(
				"AGENT_TARGET_APP_MISMATCH: application %q maps to %q for %s, got %q",
				target.AppID, expected, agentDeviceScope(device), appPackage,
			)
		}
		return nil
	}
	if !agentApplicationDeclaresPackage(targets, appPackage) {
		return fmt.Errorf(
			"AGENT_TARGET_APP_MISMATCH: package %q is not configured for application %q in this workspace",
			appPackage, target.AppID,
		)
	}
	return nil
}

func workspaceApplicationTargets(project contracts.Workspace, appID string) (map[string]string, bool) {
	for _, application := range project.Applications {
		if application.ID == appID {
			return application.Targets, true
		}
	}
	if project.AppID == appID {
		return project.Apps, true
	}
	return nil, false
}

func agentApplicationTarget(targets map[string]string, platform, kind string) string {
	if platform == "" {
		return ""
	}
	if kind != "" {
		if target := targets[platform+":"+kind]; target != "" {
			return target
		}
	}
	return targets[platform]
}

func agentApplicationDeclaresPackage(targets map[string]string, packageID string) bool {
	for _, target := range targets {
		if target == packageID {
			return true
		}
	}
	return false
}

func agentDeviceScope(device contracts.Device) string {
	if device.Kind == "" {
		return device.Platform
	}
	return device.Platform + ":" + device.Kind
}
