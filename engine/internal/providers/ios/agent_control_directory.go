package ios

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// A launched App has not received a control request when CoreDevice put the
// exact locator in its argument vector and accepted no URL launch option. The
// Agent reads that inbox entry only in response to an open-URL event.
func (p *Provider) IOSAgentWakeNotDelivered(ctx context.Context, d contracts.Device, q contracts.IOSAgentControlRequest, raw []byte) (bool, error) {
	var receipt struct {
		Info struct {
			Outcome, CommandType string
			JSONVersion          int
		}
		Result struct {
			DeviceIdentifier string
			LaunchOptions    map[string]json.RawMessage
		}
	}
	if q.Method != "hello" || contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" || receipt.Info.CommandType != "devicectl.device.process.launch" || receipt.Info.JSONVersion != 5 || !coreDeviceUUID.MatchString(receipt.Result.DeviceIdentifier) {
		return false, nil
	}
	options := receipt.Result.LaunchOptions
	// Accept only the complete known no-payload projection. An added option
	// or a different CoreDevice result version makes the receipt inconclusive.
	fields := []string{"activatedWhenStarted", "arguments", "environmentVariables", "platformSpecificOptions", "startStopped", "terminateExistingInstances", "user"}
	if len(options) != len(fields) {
		return false, nil
	}
	for _, name := range fields {
		if options[name] == nil {
			return false, nil
		}
	}
	var argv []string
	var platformOptions map[string]json.RawMessage
	if json.Unmarshal(options["arguments"], &argv) != nil || !slices.Equal(argv, []string{"--payload-url", agentControlWakeURL(q.Bootstrap.ControlPreparationID, q.RequestID)}) || json.Unmarshal(options["platformSpecificOptions"], &platformOptions) != nil || platformOptions == nil || len(platformOptions) != 0 {
		return false, nil
	}
	// Independently confirm that the original input remains in the same paired
	// App and no admission or operation was published. Directory metadata alone
	// is never used to decide whether an unknown request had effects.
	observed := p.agentControlDirectoryDiagnostic(ctx, d)
	metadata, _ := observed["metadata"].(json.RawMessage)
	var directory struct {
		DeviceIdentifier, Domain, DomainIdentifier string
		Files                                      []struct{ Name string }
	}
	if observed["identityStable"] != true || contracts.DecodeJSON(metadata, &directory) != nil || directory.DeviceIdentifier != receipt.Result.DeviceIdentifier || directory.Domain != "appDataContainer" || directory.DomainIdentifier != agentBundleID || len(directory.Files) != 1 || directory.Files[0].Name != "in-"+agentControlLocator(q.Bootstrap.ControlPreparationID, q.RequestID)+".json" {
		return false, errors.New("IOS_AGENT_CONTROL_UNADMITTED_INBOX_UNCONFIRMED")
	}
	return true, nil
}

// info files returns directory metadata, never file contents. Keep only its
// bounded result envelope; command arguments and human-readable errors are not
// durable diagnostics. None of these facts constitutes owner/closure proof.
func (p *Provider) agentControlDirectoryDiagnostic(ctx context.Context, d contracts.Device) map[string]any {
	diagnostic := map[string]any{
		"contract":   "ios_agent_control_directory_metadata_v1",
		"domainType": "appDataContainer", "domainIdentifier": agentBundleID,
		"subdirectory": agentControlContainer, "recursive": false,
		"identityBeforeVerified": false, "identityAfterVerified": false,
	}
	failure := func(stage string, err error) map[string]any {
		return (&agentControlReadError{stage: stage, cause: err}).IOSAgentControlReadDiagnostic()
	}
	udid, _, err := iosTarget(d)
	if err != nil {
		diagnostic["identityBeforeError"] = failure("target_identity", err)
		return diagnostic
	}
	core, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		diagnostic["identityBeforeError"] = failure("device_identity_before", err)
		return diagnostic
	}
	diagnostic["identityBeforeVerified"] = true
	raw, listErr := providers.Run(ctx, providers.Command{Tool: p.Tool, OutputLimit: 64 << 10, Args: []string{
		"devicectl", "device", "info", "files", "--device", udid,
		"--domain-type", "appDataContainer", "--domain-identifier", agentBundleID,
		"--subdirectory", agentControlContainer, "--no-recurse",
		"--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json",
	}})
	// Bracket even a failed directory command. Its error and a changed physical
	// identity are separate diagnostic facts, neither swallowed by the other.
	after, identityErr := p.physicalCoreDevice(ctx, udid)
	if identityErr == nil && after != core {
		identityErr = errors.New("IOS_AGENT_CONTROL_DEVICE_CHANGED")
	}
	if identityErr != nil {
		diagnostic["identityAfterError"] = failure("device_identity_after", identityErr)
	} else {
		diagnostic["identityAfterVerified"] = true
	}
	if listErr != nil {
		diagnostic["listError"] = failure("directory_list", listErr)
		return diagnostic
	}
	var envelope struct {
		Info struct {
			Outcome string `json:"outcome"`
		} `json:"info"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Info.Outcome != "success" || len(envelope.Result) == 0 || envelope.Result[0] != '{' {
		diagnostic["listError"] = failure("directory_metadata", errors.New("IOS_AGENT_CONTROL_DIRECTORY_METADATA_UNCONFIRMED"))
		return diagnostic
	}
	diagnostic["listSucceeded"] = true
	// Preserve the listing even when the after-check failed, but explicitly mark
	// whether it can be attributed to the same physical device observation.
	diagnostic["identityStable"] = identityErr == nil
	diagnostic["metadata"] = envelope.Result
	return diagnostic
}
