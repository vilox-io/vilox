package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

type WirelessRequest struct{ Address, PairAddress, PairCode string }
type pairCodeKey struct{}

func WithPairCode(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, pairCodeKey{}, code)
}
func DebugTarget(d contracts.Device) string {
	if d.DebugTarget != "" {
		return d.DebugTarget
	}
	return strings.TrimPrefix(d.PlatformIdentityRef, d.Platform+":")
}
func addressValid(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, e := strconv.Atoi(port)
	return err == nil && e == nil && net.ParseIP(host) != nil && number > 0 && number <= 65535
}
func (p *PlatformProvider) planWireless(ctx context.Context, r contracts.PreparationRecord) (contracts.PreparationRecord, error) {
	if p.Name != "android" && p.Name != "harmony" {
		return r, errors.New("WIRELESS_PLATFORM_UNSUPPORTED")
	}
	if !addressValid(Parameter(r, "address")) {
		return r, errors.New("EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED")
	}
	if Parameter(r, "pairAddress") != "" {
		code, _ := ctx.Value(pairCodeKey{}).(string)
		if p.Name != "android" || !addressValid(Parameter(r, "pairAddress")) || len(code) < 6 || len(code) > 12 {
			return r, errors.New("ANDROID_WIRELESS_PAIRING_FIELDS_REQUIRED")
		}
		AddStep(&r, "wireless_pair")
	}
	if BindingString(r, "clientBundleRef") == "" {
		return r, errors.New("PREPARED_NATIVE_IDENTITY_REQUIRED")
	}
	// Port choice is durably recorded before the forwarding step can execute.
	present, e := p.debugTargetPresent(ctx, Parameter(r, "address"))
	if e != nil {
		return r, e
	}
	r.Parameters["reuseDebugConnection"] = present
	AddStep(&r, "wireless_port")
	if present {
		AddStep(&r, "wireless_connect")
	} else {
		AddStep(&r, "wireless_connect", "wireless_connection")
	}
	AddStep(&r, "wireless_forward", "native_forward")
	AddStep(&r, "wireless_native", "native_transport")
	return r, nil
}
func (p *PlatformProvider) executeWireless(ctx context.Context, r contracts.PreparationRecord, index int) (PreparationResult, error) {
	address := Parameter(r, "address")
	switch r.Steps[index].Kind {
	case "wireless_pair":
		code, _ := ctx.Value(pairCodeKey{}).(string)
		if code == "" {
			return PreparationResult{}, errors.New("EPHEMERAL_PAIR_CODE_UNAVAILABLE")
		}
		if out, err := Run(ctx, Command{Tool: p.Tool, Args: []string{"pair", Parameter(r, "pairAddress")}, Stdin: []byte(code + "\n"), Timeout: 20 * time.Second}); err != nil || !strings.Contains(strings.ToLower(string(out)), "successfully paired") {
			return PreparationResult{}, errors.New("ANDROID_WIRELESS_PAIRING_UNCONFIRMED")
		}
	case "wireless_port":
		port, err := FreePort()
		if err != nil {
			return PreparationResult{}, err
		}
		return PreparationResult{Binding: map[string]any{"forwardPort": port, "forwardTarget": "tcp:37191", "debugTarget": address, "endpoint": "https://127.0.0.1:" + strconv.Itoa(port)}}, nil
	case "wireless_connect":
		if reuse, _ := r.Parameters["reuseDebugConnection"].(bool); reuse {
			return PreparationResult{}, nil
		}
		args := []string{"connect", address}
		if p.Name == "harmony" {
			args = []string{"tconn", address}
		}
		out, err := Run(ctx, Command{Tool: p.Tool, Args: args})
		if err != nil {
			return PreparationResult{}, err
		}
		text := strings.ToLower(string(out))
		success := strings.Contains(text, "connected to ") || strings.Contains(text, "connect ok") || strings.Contains(text, "target is connected")
		if !success {
			return PreparationResult{}, errors.New("WIRELESS_CONNECTION_UNCONFIRMED")
		}
		resources := FinishedResources(r, index, "network-debug-target:"+address, true)
		if strings.Contains(text, "already connected") || strings.Contains(text, "target is connected") {
			for i := range resources {
				resources[i].Status = "closed"
				resources[i].ProofRef = "existing-debug-connection-not-owned"
			}
		}
		return PreparationResult{Resources: resources}, nil

	case "wireless_forward":
		port := BindingInt(r, "forwardPort")
		args := []string{"-s", address, "forward", "--no-rebind", "tcp:" + strconv.Itoa(port), "tcp:37191"}
		if p.Name == "harmony" {
			args = []string{"-t", address, "fport", "tcp:" + strconv.Itoa(port), "tcp:37191"}
		}
		if _, err := Run(ctx, Command{Tool: p.Tool, Args: args}); err != nil {
			return PreparationResult{}, err
		}
		return PreparationResult{Resources: FinishedResources(r, index, "network-native-forward:"+strconv.Itoa(port), true)}, nil
	case "wireless_native":
		return p.ConnectPrepared(ctx, r, index, BindingString(r, "endpoint"), BindingString(r, "clientBundleRef"), r.BaseDevice.ControllerBinding)
	default:
		return PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
	return PreparationResult{}, nil
}
func incrementGeneration(s string) string {
	if s == "" {
		return "1"
	}
	n, e := strconv.ParseUint(s, 10, 64)
	if e != nil || n == ^uint64(0) {
		return ""
	}
	return strconv.FormatUint(n+1, 10)
}

func (p *PlatformProvider) debugTargetPresent(ctx context.Context, target string) (bool, error) {
	args := []string{"devices", "-l"}
	if p.Name == "harmony" {
		args = []string{"list", "targets"}
	}
	raw, err := Run(ctx, Command{Tool: p.Tool, Args: args})
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == target {
			return true, nil
		}
	}
	return false, nil
}
