package ios

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

const agentControlContainer = "Library/Application Support/ViloxControl"

func agentControlHash(value string) string { return digest.Hash([]byte(value)) }
func agentControlLocator(preparation, request string) string {
	return agentControlHash(preparation) + "-" + agentControlHash(request)
}
func (p *Provider) PlanIOSAgentControl(ctx context.Context, r contracts.PreparationRecord, principal string) (contracts.PreparationRecord, error) {
	if r.BaseDevice.Platform != "ios" || r.BaseDevice.Kind != "physical" || r.Kind != "agent_control" || p.AgentControlDelivery == "" {
		return r, errors.New("IOS_AGENT_CONTROL_DELIVERY_REQUIRED")
	}
	artifact, err := filepath.Abs(p.AgentControlDelivery)
	if err != nil {
		return r, err
	}
	delivery, _, entries, err := p.deliveryProducts(ctx, artifact)
	if err != nil {
		return r, err
	}
	if err = p.validateDelivery(ctx, r.BaseDevice, artifact, delivery); err != nil {
		return r, err
	}
	if err = p.SetupParameters(ctx, &r, providers.Preparation{WorkspaceID: r.WorkspaceID}, artifact); err != nil {
		return r, err
	}
	hash, err := providers.ArtifactHash(artifact)
	if err != nil {
		return r, err
	}
	r.Parameters["artifactHash"] = hash
	r.Parameters["productEntries"] = entries
	r.Parameters["iosAgentDelivery"] = delivery
	r.Parameters["principalId"] = principal
	providers.AddStep(&r, "agent_material", "private_material")
	providers.AddStep(&r, "agent_install")
	providers.AddStep(&r, "agent_bootstrap", "ios_agent_control")
	return r, nil
}
func (p *Provider) IOSAgentControlMaterial(r contracts.PreparationRecord) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "products", "vilox-ios-agent-delivery.json")
}
func (p *Provider) InitializeIOSAgentControl(ctx context.Context, r contracts.PreparationRecord) (contracts.IOSAgentControlBootstrap, error) {
	var bootstrap contracts.IOSAgentControlBootstrap
	if _, _, err := providers.FreezeTestProducts(p.Registry, r); err != nil {
		return bootstrap, err
	}
	delivery, err := deliveryFromRecord(r)
	if err != nil {
		return bootstrap, err
	}
	var identity contracts.IOSPacketTunnelDeliveryIdentity
	raw, _ := json.Marshal(deliveryIdentityFromRecord(r))
	if err = contracts.DecodeJSON(raw, &identity); err != nil {
		return bootstrap, err
	}
	if err = p.validateDelivery(ctx, r.BaseDevice, providers.Parameter(r, "artifact"), delivery); err != nil {
		return bootstrap, err
	}
	nonce := make([]byte, 32)
	if _, err = rand.Read(nonce); err != nil {
		return bootstrap, err
	}
	bootstrap = contracts.IOSAgentControlBootstrap{ProtocolVersion: "1", ControlPreparationID: r.PreparationID, DeviceID: r.DeviceID, HardwareIdentity: r.BaseDevice.PlatformIdentityRef, WorkspaceID: r.WorkspaceID, PrincipalID: providers.Parameter(r, "principalId"), EngineIdentity: r.StudioInstance, NetworkSessionID: providers.Parameter(r, "networkSessionId"), Nonce: hex.EncodeToString(nonce), Delivery: identity}
	return bootstrap, contracts.Validate("IOSAgentControlBootstrap", bootstrap)
}
func (p *Provider) executeAgentControlTool(ctx context.Context, d contracts.Device, r providers.AppRequest, c providers.AppCommands) (string, error) {
	q := r.IOSAgentControl
	if d.Platform != "ios" || d.Kind != "physical" || q == nil || q.ControlPreparationID == "" || q.RequestID == "" {
		return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_TOOL_INVALID"))
	}
	udid, _, err := iosTarget(d)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	core, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if _, _, err = providers.IOSControlRoute(ctx, p.Tool, udid); err != nil {
		return "", providers.RejectApp(err)
	}
	args := []string{"devicectl", "device"}
	switch q.Stage {
	case "install":
		if r.AppID != agentBundleID || !filepath.IsAbs(q.Source) {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_INSTALL_MATERIAL_REQUIRED"))
		}
		bytes, e := os.ReadFile(q.Source)
		if e != nil || digest.Hash(bytes) != q.SHA256 {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_MATERIAL_CHANGED"))
		}
		delivery, e := readDelivery(q.Source)
		if e != nil {
			return "", providers.RejectApp(e)
		}
		if e = p.validateDelivery(ctx, d, q.Source, delivery); e != nil {
			return "", providers.RejectApp(e)
		}
		bundle, e := deliveryPath(filepath.Dir(q.Source), componentByRole(delivery, "agent").Path)
		if e != nil {
			return "", providers.RejectApp(e)
		}
		return p.installBundle(ctx, d, agentBundleID, bundle, c.Run)
	case "deliver":
		if r.AppID != agentBundleID || !filepath.IsAbs(q.Source) || !deliveryHash.MatchString(q.SHA256) {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_MATERIAL_INVALID"))
		}
		bytes, e := os.ReadFile(q.Source)
		if e != nil || digest.Hash(bytes) != q.SHA256 {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_MATERIAL_CHANGED"))
		}
		var envelope contracts.IOSAgentControlRequest
		if contracts.DecodeJSON(bytes, &envelope) != nil || contracts.Validate("IOSAgentControlRequest", envelope) != nil || envelope.Bootstrap.ControlPreparationID != q.ControlPreparationID || envelope.RequestID != q.RequestID || envelope.Bootstrap.DeviceID != d.DeviceID || envelope.Bootstrap.HardwareIdentity != d.PlatformIdentityRef {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_ENVELOPE_INVALID"))
		}
		args = append(args, "copy", "to", "--device", udid, "--source", q.Source, "--domain-type", "appDataContainer", "--domain-identifier", agentBundleID, "--destination", agentControlContainer+"/in-"+agentControlLocator(q.ControlPreparationID, q.RequestID)+".json")
	case "return":
		args = agentControlReturnArgs(udid, r.AppID)
	case "initialize", "wake":
		if r.AppID != agentBundleID {
			return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_TARGET_INVALID"))
		}
		if q.Stage == "wake" {
			if !filepath.IsAbs(q.Source) || !deliveryHash.MatchString(q.SHA256) {
				return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_WAKE_MATERIAL_REQUIRED"))
			}
			bytes, e := os.ReadFile(q.Source)
			if e != nil || digest.Hash(bytes) != q.SHA256 {
				return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_WAKE_MATERIAL_CHANGED"))
			}
			var envelope contracts.IOSAgentControlRequest
			if contracts.DecodeJSON(bytes, &envelope) != nil || contracts.Validate("IOSAgentControlRequest", envelope) != nil ||
				envelope.Bootstrap.ControlPreparationID != q.ControlPreparationID || envelope.RequestID != q.RequestID ||
				envelope.Bootstrap.DeviceID != d.DeviceID || envelope.Bootstrap.HardwareIdentity != d.PlatformIdentityRef {
				return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_WAKE_ENVELOPE_INVALID"))
			}
			copyRaw, e := c.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "copy", "to", "--device", udid,
				"--source", q.Source, "--domain-type", "appDataContainer", "--domain-identifier", agentBundleID,
				"--destination", agentControlContainer + "/wake.json", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}})
			if e != nil {
				return "", e
			}
			var copyResult struct {
				Info struct{ Outcome string } `json:"info"`
			}
			if contracts.DecodeJSON(copyRaw, &copyResult) != nil || copyResult.Info.Outcome != "success" {
				return "", errors.New("IOS_AGENT_CONTROL_WAKE_MATERIAL_RECEIPT_UNCONFIRMED")
			}
		}
		args = append(args, "process", "launch", "--device", udid, "--activate")
		if q.Stage == "wake" {
			args = append(args, "--payload-url", "vilox-agent-control://wake/"+agentControlHash(q.ControlPreparationID)+"/"+agentControlHash(q.RequestID))
		}
		// devicectl's process launch treats arguments after the bundle ID as
		// arguments for the app, not launch options such as --payload-url.
		args = append(args, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json", r.AppID)
	default:
		return "", providers.RejectApp(errors.New("IOS_AGENT_CONTROL_STAGE_INVALID"))
	}
	if q.Stage == "deliver" {
		args = append(args, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json")
	}
	raw, err := c.Run(ctx, providers.Command{Tool: p.Tool, Args: args})
	if err != nil {
		var failure *providers.CommandError
		if q.Stage == "return" && errors.As(err, &failure) && failure.ExitCode == 1 &&
			failure.OutputComplete && failure.ContextErr == nil && failure.Signal == nil {
			terminal, _ := p.InterpretAppFailure(d, r, providers.Command{Tool: p.Tool, Args: args}, failure.Stdout, failure.Stderr)
			if terminal != nil {
				return "", terminal
			}
		}
		return "", err
	}
	var result struct {
		Info struct{ Outcome string } `json:"info"`
	}
	if contracts.DecodeJSON(raw, &result) != nil || result.Info.Outcome != "success" {
		return "", errors.New("IOS_AGENT_CONTROL_TOOL_RECEIPT_UNCONFIRMED")
	}
	if after, e := p.physicalCoreDevice(ctx, udid); e != nil || after != core {
		return "", errors.New("IOS_AGENT_CONTROL_DEVICE_CHANGED")
	}
	return "paired-agent-control-" + q.Stage + ":" + q.RequestID + ":" + digest.Hash(raw), nil
}

func agentControlReturnArgs(udid, app string) []string {
	return []string{"devicectl", "device", "process", "launch", "--device", udid, "--activate",
		"--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json", app}
}

// A complete CoreDevice refusal can settle the original tool without dispatch.
func (p *Provider) InterpretAppFailure(d contracts.Device, r providers.AppRequest, command providers.Command, stdout, stderr []byte) (*providers.AppTerminalError, error) {
	unconfirmed := errors.New("IOS_AGENT_CONTROL_FAILURE_UNCONFIRMED")
	if d.Platform != "ios" || d.Kind != "physical" || r.Action != "ios-agent-control" || r.IOSAgentControl == nil ||
		!providers.ValidAppID(r.AppID) || command.Tool != p.Tool {
		return nil, unconfirmed
	}
	udid, _, err := iosTarget(d)
	if err != nil {
		return nil, unconfirmed
	}
	if r.IOSAgentControl.Stage == "install" && r.AppID == agentBundleID {
		source := r.IOSAgentControl.Source
		raw, err := os.ReadFile(source)
		if err != nil || !filepath.IsAbs(source) || digest.Hash(raw) != r.IOSAgentControl.SHA256 {
			return nil, unconfirmed
		}
		delivery, err := readDelivery(source)
		if err != nil {
			return nil, unconfirmed
		}
		bundle, err := deliveryPath(filepath.Dir(source), componentByRole(delivery, "agent").Path)
		if err != nil || !slices.Equal(command.Args, physicalInstallArgs(udid, bundle)) {
			return nil, unconfirmed
		}
		if terminal := physicalInstallStorageFailure(command.Args, bundle, stdout, stderr); terminal != nil {
			return terminal, nil
		}
		return nil, unconfirmed
	}
	if r.IOSAgentControl.Stage != "return" || !slices.Equal(command.Args, agentControlReturnArgs(udid, r.AppID)) {
		return nil, unconfirmed
	}
	type platformError struct {
		Domain string
		Code   int
	}
	var receipt struct {
		Info struct {
			Outcome, CommandType string
			Arguments            []string
		}
		Error struct {
			platformError
			UserInfo struct {
				BundleIdentifier  struct{ String string }
				NSUnderlyingError struct{ Error platformError }
			}
		}
	}
	if contracts.DecodeJSON(stdout, &receipt) != nil || receipt.Info.Outcome != "failed" ||
		receipt.Info.CommandType != "devicectl.device.process.launch" || !slices.Equal(receipt.Info.Arguments, command.Args) ||
		receipt.Error.Domain != "com.apple.dt.CoreDeviceError" || receipt.Error.Code != 10002 ||
		receipt.Error.UserInfo.BundleIdentifier.String != r.AppID ||
		receipt.Error.UserInfo.NSUnderlyingError.Error != (platformError{Domain: "NSOSStatusErrorDomain", Code: -10814}) {
		return nil, unconfirmed
	}
	return &providers.AppTerminalError{Code: "IOS_AGENT_CONTROL_RETURN_APP_NOT_INSTALLED",
		Proof: "coredevice-return-app-not-installed:" + digest.Hash(stdout), Stdout: stdout, Stderr: stderr}, nil
}
func (p *Provider) copyAgentControlFile(ctx context.Context, d contracts.Device, name string) ([]byte, error) {
	return p.copyAgentPrivateFile(ctx, d, "appDataContainer", agentBundleID, agentControlContainer+"/"+name)
}
func (p *Provider) copyAgentPrivateFile(ctx context.Context, d contracts.Device, domain, identifier, path string) (data []byte, readErr error) {
	stage := "target_identity"
	defer func() { readErr = agentControlReadFailure(stage, readErr) }()
	udid, _, err := iosTarget(d)
	if err != nil {
		return nil, err
	}
	stage = "device_identity_before"
	core, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return nil, err
	}
	stage = "local_material"
	dir, err := os.MkdirTemp("", "vilox-agent-control-read-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dst := filepath.Join(dir, "response.json")
	stage = "copy_from"
	_, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "copy", "from", "--device", udid, "--domain-type", domain, "--domain-identifier", identifier, "--source", path, "--destination", dst, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}})
	if err != nil {
		var command *providers.CommandError
		if errors.As(err, &command) && agentControlFileAbsent(command.Stdout) {
			return nil, &providers.IOSAgentControlResponsePending{}
		}
		return nil, err
	}
	stage = "local_file_read"
	data, err = os.ReadFile(dst)
	if err != nil {
		return nil, err
	}
	if len(data) > 8<<20 {
		return nil, errors.New("IOS_AGENT_CONTROL_RESPONSE_TOO_LARGE")
	}
	stage = "device_identity_after"
	after, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return nil, err
	}
	if after != core {
		return nil, errors.New("IOS_AGENT_CONTROL_DEVICE_CHANGED")
	}
	return data, nil
}
func (p *Provider) ReadIOSAgentControl(ctx context.Context, d contracts.Device, q contracts.IOSAgentControlRequest) (response contracts.IOSAgentControlResponse, readErr error) {
	stage := "original_operation"
	defer func() { readErr = agentControlReadFailure(stage, readErr) }()
	locator := agentControlLocator(q.Bootstrap.ControlPreparationID, q.RequestID)
	// Swift durably commits the original operation response before publishing
	// out-*.json. The publication copy is not an admission or completion source.
	name := "op-" + locator + ".json"
	data, err := p.copyAgentControlFile(ctx, d, name)
	if err != nil {
		if agentControlOriginalNodePending(err, name) {
			return response, errors.Join(&providers.IOSAgentControlResponsePending{}, err)
		}
		return response, err
	}
	var operation struct {
		Request     contracts.IOSAgentControlRequest   `json:"request"`
		Fingerprint string                             `json:"fingerprint"`
		Response    *contracts.IOSAgentControlResponse `json:"response"`
	}
	if contracts.DecodeJSON(data, &operation) != nil || !reflect.DeepEqual(operation.Request, q) {
		return response, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED")
	}
	fingerprint, err := IOSAgentControlSHA(q)
	if err != nil || operation.Fingerprint != fingerprint {
		return response, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED")
	}
	if operation.Response != nil {
		response = *operation.Response
	} else if q.Method == "close" {
		// Close revokes owner admission before committing the operation result.
		// Its original matching owner terminal is the other authoritative proof.
		stage = "original_owner"
		data, err = p.copyAgentControlFile(ctx, d, "owner.json")
		if err != nil {
			return response, err
		}
		var owner struct {
			Bootstrap        contracts.IOSAgentControlBootstrap `json:"bootstrap"`
			Hash             string                             `json:"hash"`
			Closed           bool                               `json:"closed"`
			TerminalResponse *contracts.IOSAgentControlResponse `json:"terminalResponse"`
		}
		if contracts.DecodeJSON(data, &owner) != nil || !reflect.DeepEqual(owner.Bootstrap, q.Bootstrap) || owner.Hash != q.BootstrapSHA256 {
			return response, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
		}
		if !owner.Closed || owner.TerminalResponse == nil {
			return response, &providers.IOSAgentControlResponsePending{}
		}
		response = *owner.TerminalResponse
	} else {
		return response, &providers.IOSAgentControlResponsePending{}
	}
	stage = "response_identity"
	if contracts.Validate("IOSAgentControlResponse", response) != nil || response.ControlPreparationID != q.Bootstrap.ControlPreparationID || response.DeviceID != d.DeviceID || response.BootstrapSHA256 != q.BootstrapSHA256 || response.RequestID != q.RequestID || response.Nonce != q.Nonce || response.PayloadSHA256 != q.PayloadSHA256 || !reflect.DeepEqual(response.SourceIdentity.Delivery, q.Bootstrap.Delivery) || response.SourceIdentity.AppGroupID != agentAppGroup {
		return response, errors.New("IOS_AGENT_CONTROL_RESPONSE_IDENTITY_CHANGED")
	}
	return response, nil
}

// Read the admission independently of hello publication. CoreDevice brackets
// this read with physical-device identity checks just like operation reads.
func (p *Provider) ReadIOSAgentControlOwner(ctx context.Context, d contracts.Device, bootstrap contracts.IOSAgentControlBootstrap) (result providers.IOSAgentControlOwner, readErr error) {
	defer func() { readErr = agentControlReadFailure("original_owner", readErr) }()
	if contracts.Validate("IOSAgentControlBootstrap", bootstrap) != nil || d.Platform != "ios" || d.Kind != "physical" || bootstrap.DeviceID != d.DeviceID || bootstrap.HardwareIdentity != d.PlatformIdentityRef {
		return result, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	hash, err := IOSAgentControlSHA(bootstrap)
	if err != nil {
		return result, err
	}
	data, err := p.copyAgentControlFile(ctx, d, "owner.json")
	if err != nil {
		// Diagnose this failed read once; directory metadata cannot settle the
		// owner or replace the original copy error.
		failure := agentControlReadFailure("original_owner", err)
		var diagnostic *agentControlReadError
		if !errors.As(failure, &diagnostic) {
			diagnostic = &agentControlReadError{stage: "original_owner", cause: failure}
			failure = diagnostic
		}
		diagnostic.directory = p.agentControlDirectoryDiagnostic(ctx, d)
		return result, failure
	}
	var owner struct {
		Bootstrap        contracts.IOSAgentControlBootstrap `json:"bootstrap"`
		Hash             string                             `json:"hash"`
		Closed           *bool                              `json:"closed"`
		TerminalResponse *contracts.IOSAgentControlResponse `json:"terminalResponse"`
	}
	if contracts.DecodeJSON(data, &owner) != nil || !reflect.DeepEqual(owner.Bootstrap, bootstrap) || owner.Hash != hash || owner.Closed == nil {
		return result, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	if *owner.Closed {
		response := owner.TerminalResponse
		if response == nil || contracts.Validate("IOSAgentControlResponse", *response) != nil || response.ControlPreparationID != bootstrap.ControlPreparationID || response.DeviceID != d.DeviceID || response.BootstrapSHA256 != hash || !reflect.DeepEqual(response.SourceIdentity.Delivery, bootstrap.Delivery) || response.SourceIdentity.AppGroupID != agentAppGroup || response.State != "completed" || !response.Quiescent {
			return result, errors.New("IOS_AGENT_CONTROL_OWNER_TERMINAL_UNCONFIRMED")
		}
	} else if owner.TerminalResponse != nil {
		return result, errors.New("IOS_AGENT_CONTROL_OWNER_TERMINAL_UNCONFIRMED")
	}
	return providers.IOSAgentControlOwner{BootstrapSHA256: hash, Closed: *owner.Closed, TerminalResponse: owner.TerminalResponse}, nil
}

// Bootstrap hashing is canonical across Go and Swift. Payload hashing instead
// uses the exact admitted payloadJson bytes; neither is inferred from an ID.
func IOSAgentControlCanonical(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var v any
	if err = json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err = enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
func IOSAgentControlSHA(value any) (string, error) {
	b, err := IOSAgentControlCanonical(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Only a structured platform file-not-found is publication pending. Permission,
// domain, device identity and unrecognized tool errors are returned unchanged.
func agentControlFileAbsent(raw []byte) bool {
	absent := false
	walkAgentControlNSError(raw, func(code agentControlPlatformCode) bool {
		absent = code.Domain == "NSPOSIXErrorDomain" && code.Code == 2 || code.Domain == "NSCocoaErrorDomain" && code.Code == 260
		return absent
	})
	return absent
}

func (p *Provider) CloseIOSAgentControlMaterial(ctx context.Context, r contracts.PreparationRecord, c contracts.ResourceClosure) (string, error) {
	if r.Kind != "agent_control" || c.Kind != "private_material" {
		return "", errors.New("IOS_AGENT_CONTROL_MATERIAL_OWNER_CHANGED")
	}
	closed := false
	for _, resource := range r.Resources {
		if resource.Kind == "ios_agent_control" && resource.Status == "closed" && resource.ProofRef != "" {
			closed = true
		}
	}
	if !closed {
		return "", errors.New("IOS_AGENT_CONTROL_ADMISSION_STILL_OPEN")
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, c)
}
