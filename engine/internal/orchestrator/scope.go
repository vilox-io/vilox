package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

func declaredMockScopes(config map[string]any) (map[string]any, error) {
	if _, exists := config["rules"]; exists {
		return nil, errors.New("UNSCOPED_MOCK_RULES_UNSUPPORTED")
	}
	value, exists := config["mockScopes"]
	if !exists {
		return nil, nil
	}
	scopes, ok := value.(map[string]any)
	if !ok || scopes == nil {
		return nil, errors.New("INVALID_MOCK_SCOPES")
	}
	for scope, value := range scopes {
		rules, ok := value.([]any)
		if strings.TrimSpace(scope) == "" || !ok || rules == nil {
			return nil, errors.New("INVALID_MOCK_SCOPES")
		}
		for _, value := range rules {
			if rule, ok := value.(map[string]any); !ok || rule == nil {
				return nil, errors.New("INVALID_MOCK_SCOPES")
			}
		}
	}
	return scopes, nil
}

func networkRules(ctx context.Context, d workersup.Definition, t workersup.ManifestTest) ([]netplane.Rule, error) {
	scopes, err := declaredMockScopes(d.Config)
	if err != nil {
		return nil, err
	}
	var value any = []any{}
	if t.Options.Network.Scope != "" {
		var exists bool
		value, exists = scopes[t.Options.Network.Scope]
		if !exists {
			return nil, errors.New("MOCK_SCOPE_MISSING")
		}
	}
	resolved, e := substitute(value, t.Options.Network.Vars)
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(resolved)
	if e != nil {
		return nil, e
	}
	var rules []netplane.Rule
	if e = json.Unmarshal(raw, &rules); e != nil {
		return nil, e
	}
	if e = netplane.ValidateRules(ctx, rules); e != nil {
		return nil, e
	}
	return rules, nil
}

func testCaptureDeclared(t workersup.ManifestTest) bool {
	if t.Options.Network.RequiresTls || t.Options.Network.Scope != "" || networkEnvironmentEffective(t.Options.Network.Environment) {
		return true
	}
	for _, requirement := range t.Options.Requires {
		switch value := requirement.(type) {
		case string:
			if value == "network" {
				return true
			}
		case map[string]any:
			if value["source"] == "network" {
				return true
			}
		}
	}
	return false
}

func networkEnvironmentEffective(environment *contracts.NetworkEnvironment) bool {
	return environment != nil &&
		(len(environment.HostsOverrides) != 0 || len(environment.RequestHeaderOverrides) != 0 || len(environment.UpstreamCAs) != 0)
}

type cellCapture struct {
	route            netplane.CaptureRoute
	rules            []netplane.Rule
	required         bool
	requiresDeviceCA bool
	err              error
}

func (w WorkspaceSnapshot) networkFor(test workersup.ManifestTest) *contracts.NetworkEnvironment {
	if override := test.Options.Network.Environment; override != nil {
		return override
	}
	return w.NetworkEnvironment
}

func planCellCapture(ctx context.Context, definition workersup.Definition, test workersup.ManifestTest, scene []netplane.Rule) cellCapture {
	rules, err := networkRules(ctx, definition, test)
	if err != nil {
		return cellCapture{err: err}
	}
	frozen := definitionWorkspaceSnapshot(definition)
	environment := frozen.networkFor(test)
	route, err := netplane.CompileCaptureRoute(frozen.CaptureHosts, environment, rules, scene)
	if err != nil {
		return cellCapture{err: err}
	}
	defaults := len(frozen.CaptureHosts) != 0 || networkEnvironmentEffective(environment)
	required := len(scene) != 0 || testCaptureDeclared(test) || (!test.Options.Network.ProxyOptional && defaults)
	// The declaration describes a future route. It does not widen the set
	// of hosts intercepted before that runtime rule has been registered.
	return cellCapture{
		route: route, rules: rules, required: required,
		requiresDeviceCA: test.Options.Network.RequiresTls || route.RequiresDeviceCA(),
	}
}

// Optional cells can share the batch proxy. No workspace lookup here:
// the effective inputs for every applicable cell have already been frozen.
func batchCaptureInUse(n *netplane.Netplane, deviceID string, batch []*queuedCell) bool {
	if n.DeviceProxy(deviceID) != "" {
		return true
	}
	for _, item := range batch {
		if item.capture.required {
			return true
		}
	}
	return false
}

func substitute(v any, vars map[string]any) (any, error) {
	switch x := v.(type) {
	case string:
		for key, value := range vars {
			if strings.Contains(x, "{{"+key+"}}") {
				text, ok := value.(string)
				if !ok {
					b, e := json.Marshal(value)
					if e != nil {
						return nil, e
					}
					text = string(b)
				}
				x = strings.ReplaceAll(x, "{{"+key+"}}", text)
			}
		}
		if strings.Contains(x, "{{") {
			return nil, errors.New("UNRESOLVED_MOCK_VARIABLE")
		}
		return x, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			resolved, e := substitute(item, vars)
			if e != nil {
				return nil, e
			}
			out[i] = resolved
		}
		return out, nil
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			resolved, e := substitute(item, vars)
			if e != nil {
				return nil, e
			}
			out[k] = resolved
		}
		return out, nil
	default:
		return x, nil
	}
}

func configuredAppID(definition workersup.Definition, platform string) string {
	apps, _ := definition.Config["app"].(map[string]any)
	platformApp, _ := apps[platform].(map[string]any)
	id, _ := platformApp["id"].(string)
	return id
}

// declaredArtifactForApp reads the artifact the project configuration declares for
// this device from vilox.config.ts's app block. The declaration sits next to
// the App id because both describe the same tested application: the id is
// what the device resolves, the artifact is the build the workspace produces.
// A string applies to every runtime kind; an object distinguishes simulator
// and physical builds because iOS produces a different artifact for each.
// Ambiguity — an object without an entry for the device's kind — resolves to
// no artifact rather than guessing, because a wrong artifact cover-installs
// over whatever the device carries.
func declaredArtifactForApp(definition workersup.Definition, device contracts.Device, appID string) string {
	if appID == "" || configuredAppID(definition, device.Platform) != appID {
		return ""
	}
	apps, _ := definition.Config["app"].(map[string]any)
	platformApp, _ := apps[device.Platform].(map[string]any)
	declaration, exists := platformApp["artifact"]
	if !exists {
		return ""
	}
	if path, _ := declaration.(string); path != "" {
		return path
	}
	kinds, _ := declaration.(map[string]any)
	path, _ := kinds[device.Kind].(string)
	return path
}

// One target owns the physical package, installation input and reset
// policy for a case on this device. The root is applied only after imported
// declarations have been checked as workspace-relative paths.
type cellTarget struct {
	app      contracts.RunCellApp
	artifact string
	reset    string
}

// Bind the frozen workspace once for each device. Different cases can still
// select different applications and reset policies within this batch.
type deviceTargets struct {
	workspace   WorkspaceSnapshot
	device      contracts.Device
	artifactApp string
	artifact    string
}

func planDeviceTargets(def workersup.Definition, device contracts.Device, override string) deviceTargets {
	workspace := definitionWorkspaceSnapshot(def)
	configured := configuredAppID(def, device.Platform)
	artifact := declaredArtifactForApp(def, device, configured)
	if override != "" {
		artifact = override
		if configured == "" {
			configured = contracts.AppID(workspace.Apps, device.Platform, device.Kind)
		}
	}
	return deviceTargets{workspace: workspace, device: device, artifactApp: configured, artifact: artifact}
}

func (targets deviceTargets) resolveCellTarget(logicalID, reset string) (cellTarget, error) {
	packageID, err := targets.workspace.resolveRunApp(targets.device, logicalID)
	if err != nil {
		return cellTarget{}, err
	}
	artifact := ""
	if packageID == targets.artifactApp {
		artifact = targets.artifact
	}
	if reset == "reinstall" && artifact == "" {
		return cellTarget{}, errors.New("REINSTALL_ARTIFACT_REQUIRED")
	}
	app := cellApp(logicalID, packageID, artifact)
	return cellTarget{app: app, artifact: artifact, reset: reset}, nil
}

func (target cellTarget) installPath(root string) string {
	if target.artifact == "" || filepath.IsAbs(target.artifact) {
		return target.artifact
	}
	return filepath.Join(root, target.artifact)
}
