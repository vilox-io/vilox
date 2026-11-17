package ios

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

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
