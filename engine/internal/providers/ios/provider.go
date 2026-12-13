package ios

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const runnerOnlyTesting = "-only-testing:ViloxAutomation/ViloxAutomationTests/testRunNativeServer"

type Provider struct {
	*providers.PlatformProvider
	WebInspector              string
	ExecutorArtifactSimulator string
	ExecutorArtifactPhysical  string
	RunnerBrandScript         string
	// StateRoot is the Engine state directory. Wi-Fi proxy ownership is
	// recorded next to netplane's ports.json so teardown survives a restart.
	StateRoot                         string
	plistTool, processTool, xcodeTool string
}

func (p *Provider) ObserveCandidate(ctx context.Context, d contracts.Device, selector contracts.Selector) (providers.RawObservation, error) {
	wanted := map[string]bool{"visible": true}
	var collect func(any)
	collect = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for key, child := range value {
				switch key {
				case "text", "label", "placeholder", "checked", "focused", "selected", "clickable":
					wanted[key] = true
				case "hasText", "hasNotText":
					wanted["text"] = true
				}
				collect(child)
			}
		case []any:
			for _, child := range value {
				collect(child)
			}
		}
	}
	collect(selector)
	fields := make([]string, 0, len(wanted))
	for _, field := range []string{"visible", "text", "label", "placeholder", "checked", "focused", "selected", "clickable"} {
		if wanted[field] {
			fields = append(fields, field)
		}
	}
	return p.Registry.ObserveCandidate(ctx, d, selector, fields)
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Tool: tool, Registry: r}, plistTool: "plutil", processTool: "/bin/ps", xcodeTool: "xcodebuild"}
	if r != nil && r.Root != "" {
		// Registry.Root is <engine root>/preparation; proxy ownership belongs
		// to the Engine state root alongside netplane's ports.json.
		p.StateRoot = filepath.Dir(r.Root)
	}
	p.RuntimeBoot = p.runtimeBoot
	p.OpenPreparedAgent = func(ctx context.Context, rec contracts.PreparationRecord, endpoint string) (*providers.Agent, error) {
		_, simulator, err := iosTarget(rec.BaseDevice)
		if err != nil {
			return nil, err
		}
		if simulator {
			// Simulators share the Mac kernel; loopback never drifts, so the
			// prepared endpoint is already the exact carrier.
			if err := providers.VerifyIOSSimulator(ctx, tool, rec.BaseDevice); err != nil {
				return nil, err
			}
			return providers.NewAgent(endpoint)
		}
		return p.dialPreparedPhysical(ctx, rec, endpoint)
	}
	return p
}

func (p *Provider) physicalPreparationRoute(ctx context.Context, udid, transport string) (string, error) {
	if transport != "" && transport != "usb" && transport != "network" {
		return "", &providers.PrepareError{Code: "IOS_USES_PAIRED_COREDEVICE_CARRIER", BeforeEffect: true}
	}
	endpoint, carrier, err := providers.IOSControlRoute(ctx, p.Tool, udid)
	if err != nil {
		return "", err
	}
	if transport != "" {
		if carrier.Kind != "usb" && carrier.Kind != "wifi" {
			return "", &providers.PrepareError{Code: "IOS_DEVICE_ROUTE_MISMATCH", BeforeEffect: true}
		}
		expected := "usb"
		if transport == "network" {
			expected = "wifi"
		}
		if carrier.Kind != expected {
			return "", &providers.PrepareError{Code: "IOS_DEVICE_ROUTE_MISMATCH", BeforeEffect: true}
		}
	}
	return endpoint, nil
}

func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	identity, simulator, targetErr := iosTarget(r.BaseDevice)
	if targetErr != nil {
		return r, targetErr
	}
	if prep.Artifact == "" {
		if simulator {
			prep.Artifact = p.ExecutorArtifactSimulator
		} else {
			prep.Artifact = p.ExecutorArtifactPhysical
		}
	}
	if simulator {
		if e := providers.VerifyIOSSimulator(ctx, p.Tool, r.BaseDevice); e != nil {
			return r, e
		}
	} else {
		actualEndpoint, routeErr := p.physicalPreparationRoute(ctx, identity, prep.Transport)
		if routeErr != nil {
			return r, routeErr
		}
		r.Parameters["endpoint"] = actualEndpoint
		if prep.Transport != "" {
			r.Parameters["transport"] = prep.Transport
		}
		endpoint, e := url.Parse(actualEndpoint)
		if e != nil || endpoint.Scheme != "http" || endpoint.User != nil {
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
	entries, executable, e := p.testProducts(ctx, artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["productEntries"] = entries
	r.Parameters["testDescriptor"] = filepath.Base(artifact)
	r.Parameters["runnerBundleId"] = builtRunnerBundleID
	r.Parameters["runnerExecutableName"] = executable
	if !simulator {
		if err := validatePhysicalSigningConfig(r.BaseDevice); err != nil {
			return r, &providers.PrepareError{Code: err.Error(), BeforeEffect: true}
		}
		bundleID, err := configuredRunnerBundleID(ctx, p, r.BaseDevice)
		if err != nil {
			return r, &providers.PrepareError{Code: err.Error(), BeforeEffect: true}
		}
		r.Parameters["runnerBundleId"] = bundleID
		if err := p.stopPhysicalRunner(ctx, r); err != nil {
			return r, err
		}
	}

	destination := "platform=iOS,id=" + identity
	if simulator {
		destination = "platform=iOS Simulator,id=" + identity
	}
	r.Parameters["destination"] = destination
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
func configureTestRun(testRun map[string]any, artifact, encoded, runnerBundleID string) error {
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
	hostMismatch := false
	testProductMismatch := false
	// xcodebuild supports both its original target dictionary and FormatVersion2 TestConfigurations.
	var configure func(map[string]any)
	configure = func(target map[string]any) {
		if path, ok := target["TestBundlePath"].(string); ok && filepath.Base(path) == "ViloxAutomation.xctest" {
			hostPath, hostOK := target["TestHostPath"].(string)
			if !hostOK || filepath.Base(hostPath) != runnerAppName || path != "__TESTHOST__/PlugIns/ViloxAutomation.xctest" ||
				target["IsXCTRunnerHostedTestBundle"] != true || target["IsUITestBundle"] != true {
				testProductMismatch = true
			}
			env, _ := target["EnvironmentVariables"].(map[string]any)
			if env == nil {
				env = map[string]any{}
			}
			env["VILOX_CONNECTION_BASE64"] = encoded
			target["EnvironmentVariables"] = env
			if runnerBundleID != "" {
				host, ok := target["TestHostBundleIdentifier"].(string)
				if !ok || (host != builtRunnerBundleID && host != runnerBundleID) {
					hostMismatch = true
				} else {
					target["TestHostBundleIdentifier"] = runnerBundleID
				}
			}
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
	if testProductMismatch {
		return errors.New("IOS_RUNNER_TEST_PRODUCT_INVALID")
	}
	if hostMismatch {
		return errors.New("IOS_SIGNING_TEST_DESCRIPTOR_INVALID")
	}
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
		if !simulator {
			if e = p.preparePhysicalSigning(ctx, r, products); e != nil {
				return providers.PreparationResult{}, e
			}
			bundleID, bundleErr := p.frozenRunnerIdentity(ctx, products)
			if bundleErr != nil {
				return providers.PreparationResult{}, &providers.PrepareError{Code: "IOS_SIGNING_RUNNER_PRODUCT_INVALID", BeforeEffect: true, Cause: bundleErr}
			}
			if bundleID != providers.Parameter(r, "runnerBundleId") {
				return providers.PreparationResult{}, &providers.PrepareError{Code: "IOS_SIGNING_RUNNER_PRODUCT_INVALID", BeforeEffect: true}
			}
			r.Parameters["runnerBundleId"] = bundleID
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
		// A physical runner listens on every interface: usbmuxd and the
		// CoreDevice tunnel both terminate inside the device network stack,
		// and neither carrier's addressing outlives a tunnel rebuild. The
		// simulator shares the Mac kernel, so loopback stays exact there.
		listenHost := endpoint.Hostname()
		accessToken := ""
		if !simulator {
			listenHost = "*"
			// A wildcard listener is reachable from the whole LAN, so this
			// preparation mints one token the runner demands on every request.
			// It travels only inside the xctestrun environment and this
			// Engine's own binding — never through any log or network state.
			accessToken, e = newRunnerAccessToken()
			if e != nil {
				return providers.PreparationResult{}, e
			}
		}
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, listenHost, port, providers.SystemApps(r))
		snapshot = filepath.Join(products, providers.Parameter(r, "testDescriptor"))
		testRun, e := p.readTestRun(ctx, snapshot)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		bootstrapJSON := map[string]any{}
		base, e := json.Marshal(bootstrap)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if e = json.Unmarshal(base, &bootstrapJSON); e != nil {
			return providers.PreparationResult{}, e
		}
		if accessToken != "" {
			bootstrapJSON["accessToken"] = accessToken
		}
		payload, e := json.Marshal(bootstrapJSON)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		testHostBundleID := ""
		if !simulator {
			testHostBundleID = providers.Parameter(r, "runnerBundleId")
		}
		if e = configureTestRun(testRun, snapshot, base64.StdEncoding.EncodeToString(payload), testHostBundleID); e != nil {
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
		// The Runner bootstrap owns this UI carrier.
		binding := map[string]any{"endpoint": endpointText, "configurationPreparationId": r.PreparationID}
		if accessToken != "" {
			binding["accessToken"] = accessToken
		}
		return providers.PreparationResult{Binding: binding, Resources: providers.FinishedResources(r, index)}, nil
	case "launch":
		if simulator {
			if e := p.stopScheduledSimulatorRunner(ctx, r.BaseDevice); e != nil {
				return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, e
			}
		}
		if !simulator {
			if err := p.stopPhysicalRunner(ctx, r); err != nil {
				return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, err
			}
		}

		// XCTest's failure diagnostics can keep writing after the runner exits.
		// The runner observer retains the terminal status and output directly.
		if e := p.startRunner(r, []string{
			"test-without-building", "-xctestrun", filepath.Join(dir, "run.xctestrun"),
			"-destination", providers.Parameter(r, "destination"), runnerOnlyTesting,
			"-parallel-testing-enabled", "NO", "-collect-test-diagnostics", "never",
			"-resultBundlePath", filepath.Join(dir, "result.xcresult"),
		}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	case "native_connect":
		if !simulator {
			return p.connectPreparedPhysical(ctx, r, index, providers.BindingString(r, "endpoint"))
		}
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
