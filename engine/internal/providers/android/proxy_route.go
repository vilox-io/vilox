package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) HostRoutePorts(ctx context.Context, device contracts.Device) (map[int]bool, error) {
	transport, err := p.pinLifecycleTransport(ctx, device)
	if err != nil {
		return nil, err
	}
	raw, err := transport.shell(ctx, []string{"cat", "/proc/net/tcp", "/proc/net/tcp6"})
	if err != nil {
		return nil, err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, err
	}
	return proxyroute.TCPPorts(raw)
}

func (p *Provider) PlanHostRoute(ctx context.Context, device contracts.Device, hostAddress string, devicePort int64) (map[string]string, error) {
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	transport, err := p.pinLifecycleTransport(ctx, device)
	if err != nil {
		return nil, err
	}
	// Manual capture does not require a native control preparation. Pin a real
	// kernel boot fact here so a later ADB transport reuse cannot inherit this
	// route merely because the hardware serial is unchanged.
	boot, err := transport.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	if err != nil || !bootUUID.MatchString(strings.ToLower(strings.TrimSpace(string(boot)))) {
		return nil, devicehostroute.Reject("ANDROID_PROXY_REVERSE_BOOT_UNCONFIRMED")
	}
	observedBoot := strings.ToLower(strings.TrimSpace(string(boot)))
	if device.BootIdentity != "" && device.BootIdentity != observedBoot {
		return nil, devicehostroute.Reject("ANDROID_PROXY_REVERSE_BOOT_CHANGED")
	}
	transport.boot = observedBoot
	host, err := proxyroute.TCPPort(hostAddress)
	if err != nil || devicePort < 1024 || devicePort > 65535 {
		return nil, devicehostroute.Reject("ANDROID_PROXY_REVERSE_PORT_INVALID")
	}
	remote := "tcp:" + strconv.FormatInt(devicePort, 10)
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return nil, err
	}
	found, err := proxyroute.ReverseMatch(mappings, "", remote, host)
	if err != nil || found {
		return nil, devicehostroute.Reject("ANDROID_PROXY_REVERSE_ALREADY_PRESENT")
	}
	return map[string]string{"transportId": transport.id, "identity": transport.identity, "boot": transport.boot, "deviceNode": remote, "hostNode": host, "direction": "reverse"}, nil
}

func androidReverseInventory(ctx context.Context, transport *lifecycleTransport) ([]proxyroute.Mapping, error) {
	raw, err := transport.run(ctx, []string{"reverse", "--list"}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	// Run bounds stdout at 4 MiB. A line-aligned truncation must not become
	// evidence that a mapping later in the full inventory was absent.
	if len(raw) >= 4<<20 {
		return nil, errors.New("ANDROID_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.ADBReverseInventory(raw)
}

func (p *Provider) proxyTransport(ctx context.Context, route devicehostroute.Binding) (*lifecycleTransport, string, string, error) {
	transport, device, host, err := p.proxyBinding(route)
	if err != nil {
		return nil, "", "", err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return transport, device, host, nil
}

func (p *Provider) proxyBinding(route devicehostroute.Binding) (*lifecycleTransport, string, string, error) {
	metadata := route.Metadata
	id, idErr := strconv.ParseUint(metadata["transportId"], 10, 64)
	if _, err := identityKind(metadata["identity"]); err != nil {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.DeviceAddress)
	if err != nil || deviceErr != nil || idErr != nil || id == 0 || strconv.FormatUint(id, 10) != metadata["transportId"] || metadata["hostNode"] != host || metadata["deviceNode"] != device || metadata["direction"] != "reverse" || route.PlatformIdentityRef != metadata["identity"] || !bootUUID.MatchString(metadata["boot"]) || route.BootIdentity != "" && route.BootIdentity != metadata["boot"] {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	transport := &lifecycleTransport{provider: p, id: metadata["transportId"], identity: metadata["identity"], boot: metadata["boot"]}
	return transport, device, host, nil
}

// A replacement carrier may inspect absence, but never inherits the original
// route's mutation authority. The stored binding remains unchanged.
func (p *Provider) proxyAbsenceTransport(ctx context.Context, route devicehostroute.Binding) (*lifecycleTransport, string, string, error) {
	transport, device, host, err := p.proxyBinding(route)
	if err != nil {
		return nil, "", "", err
	}
	if err = transport.verify(ctx); err == nil {
		return transport, device, host, nil
	}
	raw, inventoryErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	present, inventoryErr := preparationTransportPresent(raw, transport.id)
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	if present {
		return nil, "", "", err
	}
	id, inventoryErr := lifecycleTransportID(string(raw), route.DebugTarget)
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	inspection := &lifecycleTransport{provider: p, id: id, identity: transport.identity}
	if err = inspection.verify(ctx); err != nil {
		return nil, "", "", err
	}
	// The original carrier is gone. Absence is a fact about the same hardware
	// now, not a request to inherit the old boot's removal authority. Pin the
	// observed boot around the inventory; this transport is only used to read.
	rawBoot, err := inspection.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	observedBoot := strings.ToLower(strings.TrimSpace(string(rawBoot)))
	if err != nil || !bootUUID.MatchString(observedBoot) {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_INSPECTION_BOOT_UNCONFIRMED")
	}
	inspection.boot = observedBoot
	if err = inspection.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return inspection, device, host, nil
}

func (p *Provider) OpenHostRoute(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-declared", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", &devicehostroute.Error{Code: "ANDROID_PROXY_REVERSE_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", &devicehostroute.Error{Code: "ANDROID_PROXY_REVERSE_INVENTORY_UNAVAILABLE", BeforeEffect: true, Cause: err}
	}
	found, err := proxyroute.ReverseMatch(mappings, "", device, host)
	if err != nil || found {
		return "", devicehostroute.Reject("ANDROID_PROXY_REVERSE_ALREADY_PRESENT")
	}
	if _, err := transport.run(ctx, []string{"reverse", "--no-rebind", device, host}, 10*time.Second); err != nil {
		return "", err
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	mappings, err = androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || !found {
		return "", errors.New("ANDROID_PROXY_REVERSE_READBACK_UNCONFIRMED")
	}
	return devicehostroute.Proof("adb-reverse-ready", route), nil
}

func (p *Provider) CloseHostRoute(ctx context.Context, route devicehostroute.Binding) (proof string, resultErr error) {
	return p.closeHostRoute(ctx, route, nil, nil)
}

func (p *Provider) closeHostRoute(ctx context.Context, route devicehostroute.Binding, current *contracts.Device, beforeDispatch func() error) (proof string, resultErr error) {
	dispatched := false
	defer func() {
		if resultErr != nil && !dispatched {
			resultErr = &devicehostroute.Error{Code: "ANDROID_REVERSE_CLOSE_NOT_DISPATCHED", BeforeEffect: true, Cause: resultErr}
		}
	}()
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	var transport *lifecycleTransport
	var device, host string
	var err error
	if current == nil {
		transport, device, host, err = p.proxyTransport(ctx, route)
	} else {
		// The persistent resource owns the route. Its observation transport may
		// change, but a new carrier must prove the original hardware and boot.
		transport, device, host, err = p.proxyBinding(route)
		if err != nil {
			return "", err
		}
		transport, err = p.pinTransport(ctx, *current, transport.boot)
	}
	if err != nil {
		// An unconfirmed original-boot carrier cannot authorize a remove.
		// The existing absence reader may still prove this exact route gone
		// on the same hardware, including after a reboot; it never removes it.
		proof, absenceErr := p.ConfirmHostRouteAbsent(ctx, route)
		if absenceErr != nil {
			return "", errors.Join(err, absenceErr)
		}
		return proof, nil
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	found, err := proxyroute.ReverseMatch(mappings, "", device, host)
	if err != nil {
		return "", err
	}
	if found {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if beforeDispatch != nil {
			if err := beforeDispatch(); err != nil {
				return "", err
			}
		}
		dispatched = true
		_, removalErr := transport.run(ctx, []string{"reverse", "--remove", device}, 10*time.Second)
		if err := transport.verify(ctx); err != nil {
			return "", errors.Join(removalErr, err)
		}
		mappings, err = androidReverseInventory(ctx, transport)
		if err != nil {
			return "", errors.Join(removalErr, err)
		}
		if remains, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || remains {
			return "", errors.Join(removalErr, err, errors.New("ANDROID_PROXY_REVERSE_REMOVAL_UNCONFIRMED"))
		}
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	// A remove command may time out after applying the mutation. The exact
	// same-carrier inventory above is the authoritative outcome and supersedes
	// that command's missing receipt.
	return devicehostroute.Proof("adb-reverse-absent", route), nil
}

func (p *Provider) ConfirmHostRouteAbsent(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	transport, device, host, err := p.proxyAbsenceTransport(ctx, route)
	if err != nil {
		return "", err
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil {
		return "", err
	} else if found {
		return "", errors.New("ANDROID_PROXY_REVERSE_STILL_PRESENT")
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	return devicehostroute.Proof("adb-reverse-absent-readonly", route), nil
}

func (p *Provider) VerifyHostRoute(ctx context.Context, route devicehostroute.Binding) error {
	if route.Kind == "direct" {
		return nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return err
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || !found {
		return errors.New("ANDROID_PROXY_REVERSE_UNCONFIRMED")
	}
	return transport.verify(ctx)
}
