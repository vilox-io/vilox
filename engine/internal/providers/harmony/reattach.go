package harmony

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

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
	if err := p.restoreNativeForward(ctx, d, r); err != nil {
		return d, err
	}
	if err := p.reattachEditorService(ctx, r); err != nil {
		return d, err
	}
	return p.PlatformProvider.Reattach(ctx, d, r)
}

func nativeForwardOwner(d contracts.Device, r contracts.PreparationRecord) error {
	if r.State != "completed" {
		return errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	}
	return nativeForwardBinding(d, r)
}

// Retirement can retry after the forward resource was closed while the native
// process remained alive. The exact historical preparation and its completed
// forward step still authorize recreating that one owned transport; the native
// hello must then reprove the original session before any close effect.
func nativeForwardRetirementBinding(d contracts.Device, r contracts.PreparationRecord) error {
	return nativeForwardBindingStatus(d, r, true)
}

func retiredNativeForward(r contracts.PreparationRecord) bool {
	for _, resource := range r.Resources {
		if resource.ResourceID == r.PreparationID+":native_forward" {
			return resource.Status == "closed"
		}
	}
	return false
}

// The preparation owns this carrier until its closure is proven. Cleanup can
// restore a lost mapping to identify the old source without reopening inputs.
func nativeForwardBinding(d contracts.Device, r contracts.PreparationRecord) error {
	return nativeForwardBindingStatus(d, r, false)
}

func nativeForwardBindingStatus(d contracts.Device, r contracts.PreparationRecord, allowClosed bool) error {
	failure := errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	if d.Platform != "harmony" || r.PreparationID == "" || r.PreparationID != d.PreparationID || r.DeviceID != d.DeviceID ||
		r.CandidateDevice.SessionID != d.SessionID || d.SessionID == "" ||
		providers.BindingString(r, "platformIdentityRef") != d.PlatformIdentityRef {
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
		statusAllowed := resource.Status == "pending" || resource.Status == "unresolved" ||
			allowClosed && resource.Status == "closed" && resource.ProofRef != ""
		if resource.ResourceID != r.PreparationID+":native_forward" || resource.OwnerID != r.PreparationID ||
			resource.DeviceID != d.DeviceID || !statusAllowed {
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
	rows, err := proxyroute.HDCInventory(raw, target)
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
	return p.restoreForwardMapping(ctx, d, providers.BindingInt(r, "forwardPort"), "tcp:37191")
}

func (p *Provider) restoreForwardMapping(ctx context.Context, d contracts.Device, port int, remote string) error {
	if port < 1024 || port > 65535 || port == 8899 || remote != "tcp:37191" && remote != "tcp:37192" {
		return errors.New("HARMONY_OWNED_FORWARD_BINDING_INVALID")
	}
	local := "tcp:" + strconv.Itoa(port)
	inventory := func() (bool, error) {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "ls"}})
		if err != nil {
			return false, err
		}
		return nativeForwardPresent(raw, d.DebugTarget, local, remote)
	}
	present, err := inventory()
	if err != nil {
		return err
	}
	if present {
		listening, err := nativeForwardListenerPresent(port)
		if err != nil {
			return err
		}
		if listening {
			return p.verifyDeviceIdentity(ctx, d)
		}
		// HDC can retain a task-table row after its host-side listener exits.
		// Remove only this exact tuple, then require the inventory to prove
		// absence before restoring it. A lost removal reply is harmless when
		// the independent readback proves the row is gone.
		_, removalErr := providers.Run(ctx, providers.Command{
			Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "rm", local, remote}, Timeout: 10 * time.Second,
		})
		present, inventoryErr := inventory()
		if inventoryErr != nil {
			return errors.Join(removalErr, inventoryErr)
		}
		if present {
			return errors.Join(removalErr, errors.New("HARMONY_NATIVE_FORWARD_STALE_REMOVE_UNCONFIRMED"))
		}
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

func nativeForwardListenerPresent(port int) (bool, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err == nil {
		if closeErr := listener.Close(); closeErr != nil {
			return false, closeErr
		}
		return false, nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true, nil
	}
	return false, errors.Join(errors.New("HARMONY_NATIVE_FORWARD_LISTENER_UNCONFIRMED"), err)
}
