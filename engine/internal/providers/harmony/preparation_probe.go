package harmony

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func publicProbeKey(output, preparation string) (string, error) {
	pattern := regexp.MustCompile(`VILOX_PUBLIC ` + regexp.QuoteMeta(preparation) + ` (\{[^\r\n]+\})`)
	matches := pattern.FindAllStringSubmatch(output, -1)
	if len(matches) != 1 || strings.Contains(output, "VILOX_FAILED") {
		return "", errors.New("HARMONY_DEBUG_PUBLIC_KEY_UNCONFIRMED")
	}
	var public struct {
		InstallationKey string `json:"installationKey"`
	}
	if err := json.Unmarshal([]byte(matches[0][1]), &public); err != nil {
		return "", errors.New("HARMONY_DEBUG_PUBLIC_KEY_INVALID")
	}
	der, err := base64.StdEncoding.DecodeString(public.InstallationKey)
	if err != nil {
		return "", errors.New("HARMONY_DEBUG_PUBLIC_KEY_INVALID")
	}
	key, err := x509.ParsePKIXPublicKey(der)
	ecc, ok := key.(*ecdsa.PublicKey)
	if err != nil || !ok || ecc.Curve != elliptic.P256() {
		return "", errors.New("HARMONY_DEBUG_PUBLIC_KEY_ALGORITHM")
	}
	return public.InstallationKey, nil
}

func (p *Provider) prepareInstallationKey(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	args := []string{"aa", "test", "-b", "dev.vilox.mobile", "-m", "entry_test", "-s", "unittest", "OpenHarmonyTestRunner", "-s", "vilox_action", "keys", "-s", "vilox_preparation", r.PreparationID, "-w", "20"}
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = word(arg)
	}
	out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", providers.DebugTarget(r.BaseDevice), "shell", strings.Join(words, " ")}, Timeout: 25 * time.Second})
	if err != nil {
		// A timeout does not end a device-side test. The predeclared probe
		// resource remains pending until explicit owned cleanup is confirmed.
		return providers.PreparationResult{}, errors.New("HARMONY_KEY_PROBE_COMPLETION_UNCONFIRMED")
	}
	key, err := publicProbeKey(string(out), r.PreparationID)
	result := providers.PreparationResult{Binding: map[string]any{"keyProbeDiagnostics": probeDiagnostics(string(out), r.PreparationID)}}
	if err != nil {
		return result, err
	}
	result.Binding["installationKey"] = key
	proof, err := p.closeOwnedNativeProcess(ctx, r)
	if err != nil {
		return result, err
	}
	result.Resources = providers.FinishedResources(r, index, proof, false)
	return result, nil
}

func probeDiagnostics(output, preparation string) []string {
	// Retain only fixed stage names and numeric SDK error codes. Bootstrap
	// values, filesystem paths, tool output and arbitrary messages are excluded.
	stage := regexp.MustCompile(`VILOX_STAGE ` + regexp.QuoteMeta(preparation) + ` (module_context|installation|key_lock|key_generate|key_persist|bootstrap|schema|tls_listen|serving)(?:\r?\n|$)`)
	result := []string{}
	for _, match := range stage.FindAllStringSubmatch(output, 32) {
		result = append(result, match[1])
	}
	failure := regexp.MustCompile(`VILOX_FAILED stage=(arguments|module_context|installation|key_lock|key_generate|key_persist|bootstrap|schema|tls_listen|serving) code=([0-9]+|unknown)(?:\r?\n|$)`)
	if match := failure.FindStringSubmatch(output); len(match) == 3 {
		result = append(result, "failed:"+match[1]+":"+match[2])
	}
	return result
}

// This bundle is installed by this exact preparation and is a dedicated signed
// runner. No target App, global UiTest daemon, or unrelated process is stopped.
// Force-stop acknowledgement and exact process inventory are separate facts.
func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice, false)
}

func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, replacement bool) (string, error) {
	if providers.BindingString(r, "harmonyRunnerBundle") != "dev.vilox.mobile" {
		return "", errors.New("HARMONY_CURRENT_MOBILE_INSTALLATION_BINDING_REQUIRED")
	}
	verify := func() error {
		if !replacement {
			return p.verifyPreparationIdentity(ctx, r)
		}
		expected := providers.BindingString(r, "harmonyUDID")
		if !hardwareUDID.MatchString(expected) || carrier.PlatformIdentityRef != "harmony:"+expected {
			return errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
		}
		if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
			return err
		}
		boot, err := p.Boot(ctx, carrier)
		if err != nil || boot != r.CandidateDevice.BootIdentity {
			return errors.New("HARMONY_PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
		}
		return nil
	}
	if err := verify(); err != nil {
		return "", err
	}
	installed, testInstalled := false, false
	for _, step := range r.Steps {
		if step.Kind == "install" && step.State == "completed" {
			installed = true
		}
		if step.Kind == "install_test" && step.State == "completed" {
			testInstalled = true
		}
	}
	if !installed || !testInstalled {
		return "", errors.New("HARMONY_OWNED_RUNNER_INSTALL_RECEIPT_REQUIRED")
	}
	out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
	if err != nil || strings.ToLower(strings.TrimSpace(string(out))) != "force stop process successfully." {
		return "", errors.New("HARMONY_OWNED_RUNNER_STOP_UNCONFIRMED")
	}
	out, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_UNAVAILABLE")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_INVALID")
	}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_INVALID")
		}
		if _, err := strconv.ParseUint(fields[0], 10, 32); err != nil {
			return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_INVALID")
		}
		if fields[1] == "dev.vilox.mobile" || strings.HasPrefix(fields[1], "dev.vilox.mobile:") {
			return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
		}
	}
	if err = verify(); err != nil {
		return "", err
	}
	return "owned-harmony-test-process-closed:" + r.PreparationID, nil
}
