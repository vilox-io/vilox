package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func networkCaptureHelp(output io.Writer, method string) {
	switch method {
	case "network.prepare":
		fmt.Fprintln(output, `  --capture-scope accepts {"kind":"connection"}, {"kind":"device"}, {"kind":"shared-host"}, {"kind":"apps","appIds":["APP_ID"]}, or {"kind":"host-route","hostRouteId":"ROUTE_ID"}; supported scopes depend on the platform and owned route.`)
		fmt.Fprintln(output, `  A host-route scope selects one ready reverse route from device route list. It captures newly accepted route connections without changing App requests or Mac network settings, and does not prove App process identity. Use --service-ids '[]' for this scope.`)
		fmt.Fprintln(output, `  --authority accepts {"kind":"manual","principalId":"SESSION_OWNER"} or {"kind":"definition","definitionHash":"FROZEN_DEFINITION_HASH"}. Approval authority is separate from the Session's current owner.`)
		fmt.Fprintln(output, `  --service-ids is a JSON array of the exact selected network services. Read available services with net capture environment --session-id SESSION.`)
		fmt.Fprintln(output, `  On iOS simulators, explicitly select shared-host for the shared Mac HTTP(S) system proxy, or apps for the transparent source. Shared-host accepts manual authority only, preserves the inspected upstreams and requires the Mac to trust the listener CA before any system write.`)
		fmt.Fprintln(output, "  Use the returned generation and capture.scopeHash for human authorization. A frozen definition needs no preallocated Run ID; Run handover and manual Session restoration are automatic.")
	case "network.authorize":
		fmt.Fprintln(output, "  Reads and displays the exact current approval scope before confirmation. --expected-generation and --scope-hash must match that prepared Session. This action is unavailable through MCP.")
		fmt.Fprintln(output, "  iPhone Agent VPN preparation returns capture.facts.iosPacketTunnelPlan and iosPacketTunnelPlanHash. Pass that full plan hash as --configuration-plan-hash after inspecting the connection scope, computer identity, DNS, route policy and final configuration restoration.")
		fmt.Fprintln(output, "  A frozen definition may derive independent capture ports and nonces only within that same approved Session, computer identity, source and configuration policy. Changing the source or policy requires a new approval.")
		fmt.Fprintln(output, "  Shared Mac preparation returns capture.facts.hostProxyConfiguration. Inspect its full plan.original, plan.changes and limitations; pass plan.hash as --configuration-plan-hash to approve exactly those system settings and restoration. Shared-host capture cannot be borrowed by Run.")
		fmt.Fprintln(output, "  System permission or trust may still require platform interaction. Read current facts with net capture verify; verification reconciles the original operation without repeating it.")
	case "network.verify":
		fmt.Fprintln(output, "  Read capture.state and capture.facts separately from the Session's owner. Permission, proxy configuration, certificate trust and App TLS acceptance retain their own evidence.")
	case "network.materials":
		fmt.Fprintln(output, "  Returns base64 caDer/profile/qrPng content, guideHtml, optional qrUrl, hashes and installation/trust facts. Materials do not prove App TLS acceptance.")
	}
}

// The human approves the stored scope, rather than an opaque hash alone. The
// Engine still verifies the original generation and scope hash when authorizing.
func networkCaptureAuthorization(ctx context.Context, c *client.Client, workspace string, params map[string]any, output io.Writer) error {
	raw, err := c.Call(ctx, "network.status", workspace, map[string]any{})
	if err != nil {
		return err
	}
	var sessions []contracts.NetworkSession
	if err = json.Unmarshal(raw, &sessions); err != nil {
		return err
	}
	for _, session := range sessions {
		if session.SessionID != params["sessionId"] {
			continue
		}
		if session.Generation != params["expectedGeneration"] || session.Capture.ScopeHash != params["scopeHash"] {
			return errors.New("prepared Session generation or scope hash changed; inspect net capture status before authorizing")
		}
		packetPlan := session.Capture.Facts.IosPacketTunnelPlan
		packetPlanHash := session.Capture.Facts.IosPacketTunnelPlanHash
		if packetPlan != nil && params["configurationPlanHash"] != packetPlanHash {
			return errors.New("iPhone Agent VPN plan changed or was not selected; inspect capture.facts.iosPacketTunnelPlan before authorizing")
		}
		hostConfiguration := session.Capture.Facts.HostProxyConfiguration
		if hostConfiguration != nil && params["configurationPlanHash"] != hostConfiguration.Plan.Hash {
			return errors.New("Mac system proxy plan changed or was not selected; inspect capture.facts.hostProxyConfiguration before authorizing")
		}
		fmt.Fprintln(output, "Network capture authorization scope:")
		encoder := json.NewEncoder(output)
		encoder.SetIndent("", "  ")
		return encoder.Encode(struct {
			SessionID               string                                 `json:"sessionId"`
			Generation              string                                 `json:"generation"`
			Owner                   contracts.NetworkSessionOwner          `json:"owner"`
			ScopeHash               string                                 `json:"scopeHash"`
			Scope                   contracts.NetworkCaptureAuthorityScope `json:"scope"`
			IOSPacketTunnelPlan     *contracts.IOSPacketTunnelPlan         `json:"iosPacketTunnelPlan,omitempty"`
			IOSPacketTunnelPlanHash string                                 `json:"iosPacketTunnelPlanHash,omitempty"`
			HostProxyConfiguration  *contracts.IOSProxyPreparation         `json:"hostProxyConfiguration,omitempty"`
		}{session.SessionID, session.Generation, session.Owner, session.Capture.ScopeHash, session.Capture.Scope, packetPlan, packetPlanHash, hostConfiguration})
	}
	return errors.New("prepared Session not found; inspect net capture status before authorizing")
}
