package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

// Restore the original carrier route, never the executor. The completed
// preparation already owns this exact port/mapping and its pending closure.
// A lost fport acknowledgement leaves that same resource pending; no new
// producer or rollback deletion is introduced by reconnecting it.
func (p *Provider) Reattach(ctx context.Context, d contracts.Device, r contracts.PreparationRecord) (contracts.Device, error) {
	if err := nativeForwardOwner(d, r); err != nil {
		return d, err
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return d, err
	}
	if d.BootIdentity != "" {
		boot, err := p.Boot(ctx, d)
		if err != nil || boot != d.BootIdentity {
			return d, errors.New("HARMONY_REATTACH_BOOT_CHANGED")
		}
	}
	// OS process facts identify the already-qualified source before restoring
	// access to it. The final native hello independently checks the original
	// provider/journal/controller, including platforms without a boot nonce.
	switch providers.BindingString(r, "harmonyUiTestBackend") {
	case "public-api26":
		var saved publicUiTestSession
		raw, err := json.Marshal(r.BindingProof["harmonyPublicSession"])
		if err != nil || contracts.DecodeJSON(raw, &saved) != nil || saved.PID < 1 {
			return d, errors.New("HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED")
		}
		carrierRecord := r
		carrierRecord.BaseDevice = d
		actual, err := p.publicUiTestSource(ctx, carrierRecord)
		if err != nil {
			return d, err
		}
		if actual != saved {
			return d, errors.New("HARMONY_PUBLIC_UITEST_SOURCE_CHANGED")
		}
	case "extension":
		actual, err := p.uiTestBridgeProcess(ctx, r, d)
		if err != nil {
			return d, err
		}
		if actual.PID < 1 || actual.PID != providers.BindingInt(r, "harmonyUiTestPID") || actual.Start != providers.BindingString(r, "harmonyUiTestProcessStart") {
			return d, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
	default:
		return d, errors.New("HARMONY_UITEST_BACKEND_UNCONFIRMED")
	}
	if err := p.restoreNativeForward(ctx, d, r); err != nil {
		return d, err
	}
	return p.PlatformProvider.Reattach(ctx, d, r)
}

func nativeForwardOwner(d contracts.Device, r contracts.PreparationRecord) error {
	failure := errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	if d.Platform != "harmony" || r.State != "completed" || r.PreparationID == "" || r.PreparationID != d.PreparationID || r.DeviceID != d.DeviceID ||
		r.CandidateDevice.ProviderInstance != d.ProviderInstance || r.CandidateDevice.JournalInstanceID != d.JournalInstanceID || r.CandidateDevice.ControllerBinding != d.ControllerBinding ||
		providers.BindingString(r, "platformIdentityRef") != d.PlatformIdentityRef || providers.BindingString(r, "debugTarget") != providers.DebugTarget(d) ||
		providers.BindingString(r, "controllerBinding") != d.ControllerBinding || providers.BindingString(r, "sourceHash") != contracts.NativeSourceHashes["harmony"] {
		return failure
	}
	port := providers.BindingInt(r, "forwardPort")
	if port < 1024 || port > 65535 || port == 8899 || providers.BindingString(r, "forwardTarget") != "tcp:37191" ||
		providers.BindingString(r, "endpoint") != "http://127.0.0.1:"+strconv.Itoa(port) {
		return failure
	}
	count := 0
	for _, resource := range r.Resources {
		if resource.Kind != "native_forward" {
			continue
		}
		if resource.OwnerID != r.PreparationID || resource.DeviceID != d.DeviceID || resource.Status != "pending" {
			return failure
		}
		dispatched := false
		for _, step := range r.Steps {
			if step.Kind != "forward" && step.Kind != "wireless_forward" {
				continue
			}
			for _, id := range step.ResourceIDs {
				if id == resource.ResourceID && step.State == "completed" {
					dispatched = true
				}
			}
		}
		if !dispatched {
			return failure
		}
		count++
	}
	if count != 1 {
		return failure
	}
	return nil
}

func nativeForwardPresent(raw []byte, target, local, remote string) (bool, error) {
	if len(raw) == 0 || len(raw) >= 4<<20 || strings.TrimSpace(string(raw)) != "[Empty]" && raw[len(raw)-1] != '\n' {
		return false, errors.New("HARMONY_NATIVE_FORWARD_INVENTORY_INVALID")
	}
	rows, err := proxyroute.HDCInventory(raw)
	if err != nil {
		return false, err
	}
	found := false
	for _, row := range rows {
		if row.First != local {
			continue
		}
		if found || row.Direction != "forward" || row.Target != target || row.Second != remote {
			return false, errors.New("HARMONY_NATIVE_FORWARD_OWNER_CHANGED")
		}
		found = true
	}
	return found, nil
}

func (p *Provider) restoreNativeForward(ctx context.Context, d contracts.Device, r contracts.PreparationRecord) error {
	if err := nativeForwardOwner(d, r); err != nil {
		return err
	}
	port := providers.BindingInt(r, "forwardPort")
	local, remote := "tcp:"+strconv.Itoa(port), "tcp:37191"
	inventory := func() (bool, error) {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "ls"}})
		if err != nil {
			return false, err
		}
		return nativeForwardPresent(raw, d.DebugTarget, local, remote)
	}
	present, err := inventory()
	if err != nil || present {
		return err
	}
	// HDC binds this host socket without overwriting another listener. Check
	// availability first, then require the exact global table entry afterward.
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return errors.New("HARMONY_NATIVE_FORWARD_PORT_OCCUPIED")
	}
	if err := listener.Close(); err != nil {
		return err
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return err
	}
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", local, remote}}); err != nil {
		return err
	}
	present, err = inventory()
	if err != nil {
		return err
	}
	if !present {
		return errors.New("HARMONY_NATIVE_FORWARD_RESTORE_UNCONFIRMED")
	}
	return p.verifyDeviceIdentity(ctx, d)
}
