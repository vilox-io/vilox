package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Provider struct {
	*providers.PlatformProvider
	WebInspectorHelper                          string
	plistTool, signTool, processTool, xcodeTool string
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Tool: tool, Registry: r}, plistTool: "plutil", signTool: "codesign", processTool: "/bin/ps", xcodeTool: "xcodebuild"}
	p.RuntimeBoot = p.runtimeBoot
	return p
}
func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if r.Parameters == nil {
		r.Parameters = map[string]any{}
	}
	identity, simulator, targetErr := iosTarget(r.BaseDevice)
	if targetErr != nil {
		return r, targetErr
	}
	if r.Kind == "wireless" {
		return r, errors.New("IOS_USES_PAIRED_COREDEVICE_CARRIER")
	}
	if !strings.HasSuffix(prep.Artifact, ".xctestrun") {
		return r, &providers.PrepareError{Code: "IOS_PRESIGNED_XCTESTRUN_REQUIRED", BeforeEffect: true}
	}
	if simulator {
		if e := providers.VerifyIOSSimulator(ctx, p.Tool, r.BaseDevice); e != nil {
			return r, e
		}
		_, scheduled, e := p.runnerState(ctx, r.BaseDevice)
		if e != nil {
			return r, e
		}
		if scheduled {
			return r, &providers.PrepareError{Code: "IOS_SIMULATOR_RUNNER_ALREADY_PRESENT", BeforeEffect: true}
		}
	} else {
		actualEndpoint, routeErr := providers.IOSControlEndpoint(ctx, p.Tool, identity)
		if routeErr != nil {
			return r, routeErr
		}
		r.Parameters["endpoint"] = actualEndpoint
		endpoint, e := url.Parse(actualEndpoint)
		if e != nil || endpoint.Scheme != "http" || endpoint.User != nil || net.ParseIP(endpoint.Hostname()) == nil {
			return r, errors.New("IOS_DEVICE_TUNNEL_ADDRESS_REQUIRED")
		}
		port, e := strconv.Atoi(endpoint.Port())
		if e != nil || port < 1024 || port > 65535 || port == 8899 {
			return r, errors.New("IOS_EXPLICIT_NATIVE_PORT_REQUIRED")
		}
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	testRun, e := p.readTestRun(ctx, artifact)
	if e != nil {
		return r, e
	}
	entries, e := providers.TestProductPlan(artifact, testRun)
	if e != nil {
		return r, e
	}
	r.Parameters["productEntries"] = entries
	runnerHash, e := p.validateTestProducts(ctx, r.BaseDevice, artifact, entries)
	if e != nil {
		return r, e
	}
	r.Parameters["runnerExecutableHash"] = runnerHash
	executable, e := p.runnerProductExecutable(ctx, artifact, entries, runnerHash)
	if e != nil {
		return r, e
	}
	r.Parameters["runnerBundleId"] = runnerBundleID
	r.Parameters["runnerExecutableName"] = executable
	if !simulator {
		if err := p.requirePhysicalRunnerAbsent(ctx, r); err != nil {
			return r, err
		}
	}

	destination := "platform=iOS,id=" + identity
	if simulator {
		destination = "platform=iOS Simulator,id=" + identity
	}
	r.Parameters["destination"] = destination
	if e = configureTestRun(testRun, artifact, ""); e != nil {
		return r, e
	}
	hash, e := providers.ArtifactHash(artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["artifactHash"] = hash
	providers.AddStep(&r, "configure", "private_material")
	if simulator {
		providers.AddStep(&r, "launch", "ios_simulator_process", "native_launcher")
	} else {
		providers.AddStep(&r, "launch", "ios_physical_process", "native_launcher")
	}
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}
func (p *Provider) readTestRun(ctx context.Context, artifact string) (map[string]any, error) {
	document, e := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", artifact}})
	if e != nil {
		return nil, e
	}
	var value map[string]any
	e = json.Unmarshal(document, &value)
	return value, e
}
func configureTestRun(testRun map[string]any, artifact, encoded string) error {
	var rebase func(map[string]any)
	rebase = func(object map[string]any) {
		for key, value := range object {
			switch x := value.(type) {
			case string:
				object[key] = strings.ReplaceAll(x, "__TESTROOT__", filepath.Dir(artifact))
			case map[string]any:
				rebase(x)
			case []any:
				for index, item := range x {
					if str, ok := item.(string); ok {
						x[index] = strings.ReplaceAll(str, "__TESTROOT__", filepath.Dir(artifact))
					}
					if child, ok := item.(map[string]any); ok {
						rebase(child)
					}
				}
			}
		}
	}
	rebase(testRun)
	targets := 0
	// xcodebuild supports both its original target dictionary and FormatVersion2 TestConfigurations.
	var configure func(map[string]any)
	configure = func(target map[string]any) {
		if path, ok := target["TestBundlePath"].(string); ok && filepath.Base(path) == "ViloxAutomation.xctest" {
			env, _ := target["EnvironmentVariables"].(map[string]any)
			if env == nil {
				env = map[string]any{}
			}
			env["VILOX_CONNECTION_BASE64"] = encoded
			target["EnvironmentVariables"] = env
			targets++
		}
		for _, value := range target {
			switch x := value.(type) {
			case map[string]any:
				configure(x)
			case []any:
				for _, item := range x {
					if child, ok := item.(map[string]any); ok {
						configure(child)
					}
				}
			}
		}
	}
	configure(testRun)
	if targets != 1 {
		return errors.New("IOS_EXACT_VILOXRUNNER_TARGET_REQUIRED")
	}
	// The Runner drives explicitly allowed Apps through XCUIApplication. An
	// xctestrun target App would silently restore the removed host dependency.
	var hostless func(map[string]any) bool
	hostless = func(object map[string]any) bool {
		for key, value := range object {
			if (key == "UITargetAppPath" || key == "UITargetAppBundleIdentifier") && value != "" {
				return false
			}
			switch child := value.(type) {
			case map[string]any:
				if !hostless(child) {
					return false
				}
			case []any:
				for _, item := range child {
					if nested, ok := item.(map[string]any); ok && !hostless(nested) {
						return false
					}
				}
			}
		}
		return true
	}
	if !hostless(testRun) {
		return errors.New("IOS_RUNNER_TARGET_APP_NOT_ALLOWED")
	}
	return nil
}
func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if r.Kind == "wireless" {
		return p.PlatformProvider.ExecutePreparation(ctx, r, index)
	}
	dir := providers.PreparationDir(p.Registry, r)
	_, simulator, targetErr := iosTarget(r.BaseDevice)
	if targetErr != nil {
		return providers.PreparationResult{}, targetErr
	}
	if simulator {
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, r.BaseDevice); err != nil {
			return providers.PreparationResult{}, err
		}
	}
	switch r.Steps[index].Kind {
	case "configure":
		snapshot, products, e := providers.FreezeTestProducts(p.Registry, r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		endpointText := providers.Parameter(r, "endpoint")
		if simulator {
			port, e := providers.FreePort()
			if e != nil {
				return providers.PreparationResult{}, e
			}
			endpointText = "http://127.0.0.1:" + strconv.Itoa(port)
		}
		endpoint, _ := url.Parse(endpointText)
		port, _ := strconv.Atoi(endpoint.Port())
		if e := os.MkdirAll(dir, 0700); e != nil {
			return providers.PreparationResult{}, e
		}
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, endpoint.Hostname(), port, providers.AllowedApps(r))
		testRun, e := p.readTestRun(ctx, snapshot)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		payload, e := json.Marshal(bootstrap)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if e = configureTestRun(testRun, snapshot, base64.StdEncoding.EncodeToString(payload)); e != nil {
			return providers.PreparationResult{}, e
		}
		originalRoot := filepath.Dir(providers.Parameter(r, "artifact"))
		rewriteProductPaths(testRun, originalRoot, products)
		raw, e := json.Marshal(testRun)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		jsonFile, xmlFile := filepath.Join(dir, "run.json"), filepath.Join(dir, "run.xctestrun")
		if e = os.WriteFile(jsonFile, raw, 0600); e != nil {
			return providers.PreparationResult{}, e
		}
		if _, e = providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "xml1", "-o", xmlFile, jsonFile}}); e != nil {
			return providers.PreparationResult{}, e
		}
		if e = os.Chmod(xmlFile, 0600); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"endpoint": endpointText}, Resources: providers.FinishedResources(r, index, "scoped-xctestrun:"+r.PreparationID, true)}, nil
	case "launch":
		if simulator {
			_, scheduled, e := p.runnerState(ctx, r.BaseDevice)
			if e != nil || scheduled {
				return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "not-dispatched", false)}, errors.New("IOS_SIMULATOR_RUNNER_ALREADY_PRESENT")
			}
		}
		if !simulator {
			if err := p.requirePhysicalRunnerAbsent(ctx, r); err != nil {
				return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "not-dispatched", false)}, err
			}
		}

		if e := p.startRunner(r, []string{"test-without-building", "-xctestrun", filepath.Join(dir, "run.xctestrun"), "-destination", providers.Parameter(r, "destination"), "-only-testing:ViloxAutomation/ViloxAutomationTests/testRunNativeServer", "-parallel-testing-enabled", "NO", "-resultBundlePath", filepath.Join(dir, "result.xcresult")}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-xcodebuild:"+r.PreparationID, true)}, nil
	case "native_connect":
		return p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"))
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func rewriteProductPaths(object map[string]any, original, snapshot string) {
	for key, value := range object {
		switch v := value.(type) {
		case string:
			if strings.HasPrefix(v, original+string(filepath.Separator)) {
				object[key] = snapshot + strings.TrimPrefix(v, original)
			}
		case map[string]any:
			rewriteProductPaths(v, original, snapshot)
		case []any:
			for i, item := range v {
				switch child := item.(type) {
				case string:
					if strings.HasPrefix(child, original+string(filepath.Separator)) {
						v[i] = snapshot + strings.TrimPrefix(child, original)
					}
				case map[string]any:
					rewriteProductPaths(child, original, snapshot)
				}
			}
		}
	}
}
