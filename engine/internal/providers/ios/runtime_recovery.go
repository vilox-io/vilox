package ios

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
)

type recoveryInventory struct{ state, dataPath string }

func parseRecoveryInventory(raw []byte, d contracts.Device) (recoveryInventory, error) {
	id, sim, err := iosTarget(d)
	if err != nil || !sim {
		return recoveryInventory{}, errors.New("IOS_SIMULATOR_TARGET_REQUIRED")
	}
	var value struct {
		Devices map[string][]struct {
			UDID, State, DataPath string
			Available             *bool `json:"isAvailable"`
		} `json:"devices"`
	}
	if contracts.DecodeJSON(raw, &value) != nil || value.Devices == nil {
		return recoveryInventory{}, errors.New("IOS_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	var selected recoveryInventory
	count := 0
	for runtime, devices := range value.Devices {
		for _, device := range devices {
			if device.UDID != id {
				continue
			}
			count++
			version := strings.ReplaceAll(strings.TrimPrefix(runtime, "com.apple.CoreSimulator.SimRuntime.iOS-"), "-", ".")
			if !strings.HasPrefix(runtime, "com.apple.CoreSimulator.SimRuntime.iOS-") || device.Available == nil || !*device.Available || d.OSVersion != "" && d.OSVersion != version || (device.State != "Booted" && device.State != "Shutdown") || !filepath.IsAbs(device.DataPath) || filepath.Base(filepath.Dir(device.DataPath)) != id || filepath.Base(device.DataPath) != "data" || strings.ContainsAny(device.DataPath, "\x00\r\n") {
				return recoveryInventory{}, errors.New("IOS_SIMULATOR_RECOVERY_INVENTORY_INVALID")
			}
			selected = recoveryInventory{state: device.State, dataPath: device.DataPath}
		}
	}
	if count != 1 {
		return recoveryInventory{}, errors.New("IOS_SIMULATOR_RECOVERY_TARGET_AMBIGUOUS")
	}
	return selected, nil
}

type recoveryReader struct {
	run      func(context.Context, providers.Command) ([]byte, error)
	process  func(int) (runtimeProcess, bool, error)
	hostBoot func() (string, error)
}

func (p *Provider) recoveryReader() recoveryReader {
	return recoveryReader{run: providers.Run, process: readRuntimeProcess, hostBoot: readHostRuntimeBoot}
}
func (p *Provider) inspectRuntime(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime, reader recoveryReader) (providers.RuntimeSnapshot, error) {
	id, sim, err := iosTarget(d)
	if err != nil || !sim {
		return providers.RuntimeSnapshot{}, errors.New("IOS_SIMULATOR_TARGET_REQUIRED")
	}
	raw, err := reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "list", "devices", "--json"}, Timeout: 5 * time.Second})
	if err != nil {
		return providers.RuntimeSnapshot{}, err
	}
	inventory, err := parseRecoveryInventory(raw, d)
	if err != nil {
		return providers.RuntimeSnapshot{}, err
	}
	host, err := reader.hostBoot()
	if err != nil {
		return providers.RuntimeSnapshot{}, err
	}
	result := providers.RuntimeSnapshot{State: inventory.state}
	if old != nil {
		if err = old.Validate(d); err != nil {
			return result, err
		}
		previous, exists, e := reader.process(old.PID)
		if e != nil {
			return result, e
		}
		result.OldInstanceAbsent = host != old.HostBootUUID || !exists || previous.PID != old.PID || previous.Seconds != old.StartSeconds || previous.Microseconds != old.StartMicroseconds || previous.Executable != old.Executable
	}
	if inventory.state == "Shutdown" {
		if old == nil || !result.OldInstanceAbsent {
			return result, errors.New("SIMULATOR_SHUTDOWN_PROCESS_UNCONFIRMED")
		}
		// A stopped bootstrap has no guest processes. Confirm the simulator did
		// not boot again while its old kernel process identity was examined.
		again, e := reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "list", "devices", "--json"}, Timeout: 5 * time.Second})
		confirmed, inventoryErr := parseRecoveryInventory(again, d)
		hostAgain, hostErr := reader.hostBoot()
		if e != nil || inventoryErr != nil || confirmed != inventory || hostErr != nil || hostAgain != host {
			return result, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
		}
		result.RunnerAbsent = true
		return result, nil
	}
	raw, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "spawn", id, "launchctl", "managerpid"}, Timeout: 5 * time.Second})
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || parseErr != nil || pid <= 1 {
		return result, errors.New("SIMULATOR_MANAGER_IDENTITY_UNCONFIRMED")
	}
	process, exists, err := reader.process(pid)
	if err != nil || !exists || filepath.Base(process.Executable) != "launchd_sim" || !strings.Contains(process.Executable, ".simruntime/Contents/Resources/RuntimeRoot/sbin/launchd_sim") {
		return result, errors.New("SIMULATOR_MANAGER_EXECUTABLE_UNCONFIRMED")
	}
	raw, err = reader.run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-p", strconv.Itoa(pid), "-o", "args="}, Timeout: 5 * time.Second})
	expected := "launchd_sim " + filepath.Join(inventory.dataPath, "var/run/launchd_bootstrap.plist")
	if err != nil || strings.TrimSpace(string(raw)) != expected {
		return result, errors.New("SIMULATOR_MANAGER_DEVICE_MISMATCH")
	}
	instance := providers.SimulatorRuntime{PlatformIdentity: d.PlatformIdentityRef, HostBootUUID: host, PID: pid, StartSeconds: process.Seconds, StartMicroseconds: process.Microseconds, Executable: process.Executable}
	if err = instance.Validate(d); err != nil {
		return result, err
	}
	raw, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "spawn", id, "launchctl", "list"}, Timeout: 5 * time.Second})
	_, scheduled, inventoryErr := parseRunnerInventory(raw)
	if err != nil || inventoryErr != nil {
		return result, errors.New("IOS_SIMULATOR_PROCESS_INVENTORY_INVALID")
	}
	result.RunnerAbsent = !scheduled
	// Repeat both bootstrap and kernel process identities after the inventory;
	// a reset or PID reuse during collection invalidates the whole observation.
	raw, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "spawn", id, "launchctl", "managerpid"}, Timeout: 5 * time.Second})
	again, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	confirmed, exists, processErr := reader.process(pid)
	hostAgain, hostErr := reader.hostBoot()
	if err != nil || parseErr != nil || again != pid || processErr != nil || !exists || confirmed != process || hostErr != nil || hostAgain != host {
		return result, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
	}
	result.Instance = instance
	return result, nil
}
func (p *Provider) InspectRuntimeRecovery(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime) (providers.RuntimeSnapshot, error) {
	return p.inspectRuntime(ctx, d, old, p.recoveryReader())
}

func (p *Provider) PlanRuntimeRecoveryMaterial(ctx context.Context, d contracts.Device, prep providers.Preparation) (providers.RuntimeRecoveryMaterial, error) {
	if _, sim, err := iosTarget(d); err != nil || !sim || !strings.HasSuffix(prep.Artifact, ".xctestrun") {
		return providers.RuntimeRecoveryMaterial{}, errors.New("IOS_SIMULATOR_XCTESTRUN_REQUIRED")
	}
	artifact, err := filepath.Abs(prep.Artifact)
	if err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	document, err := readTestRun(ctx, artifact)
	if err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	entries, err := providers.TestProductPlan(artifact, document)
	if err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	runner, err := p.validateTestProducts(ctx, d, artifact, entries)
	if err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	// Reject an obsolete executor before any reset. This preflight binds
	// embedded build markers; the newly established native hello independently
	// validates both markers again before authority can release the old hold.
	if len(contracts.SchemaHash) != 64 || len(contracts.NativeSourceHashes["ios"]) != 64 {
		return providers.RuntimeRecoveryMaterial{}, errors.New("RUNTIME_RECOVERY_BUILD_IDENTITY_REQUIRED")
	}
	markerFound := false
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Path, "/ViloxAutomation.xctest/ViloxAutomation") {
			continue
		}
		executable, e := os.ReadFile(filepath.Join(filepath.Dir(artifact), entry.Path))
		if e != nil || !bytes.Contains(executable, []byte(contracts.SchemaHash)) || !bytes.Contains(executable, []byte(contracts.NativeSourceHashes["ios"])) {
			return providers.RuntimeRecoveryMaterial{}, errors.New("RUNTIME_RECOVERY_CURRENT_EXECUTOR_REQUIRED")
		}
		markerFound = true
	}
	if !markerFound {
		return providers.RuntimeRecoveryMaterial{}, errors.New("RUNTIME_RECOVERY_CURRENT_EXECUTOR_REQUIRED")
	}
	if err = configureTestRun(document, artifact, ""); err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	hash, err := providers.ArtifactHash(artifact)
	if err != nil {
		return providers.RuntimeRecoveryMaterial{}, err
	}
	matched := false
	for _, entry := range entries {
		if entry.Path == filepath.Base(artifact) && entry.Hash == hash {
			matched = true
		}
	}
	if !matched {
		return providers.RuntimeRecoveryMaterial{}, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	return providers.RuntimeRecoveryMaterial{Artifact: artifact, ArtifactHash: hash, Products: entries, RunnerHash: runner, TeamID: prep.TeamID}, err
}
func (p *Provider) FreezeRuntimeRecoveryMaterial(ctx context.Context, d contracts.Device, id string, m providers.RuntimeRecoveryMaterial) (providers.RuntimeRecoveryMaterial, error) {
	if !strings.HasPrefix(id, "runtime_recovery_") || filepath.Base(id) != id || strings.ContainsAny(id, "\x00\r\n") {
		return m, errors.New("RUNTIME_RECOVERY_OWNER_REQUIRED")
	}
	fresh, err := p.PlanRuntimeRecoveryMaterial(ctx, d, providers.Preparation{Artifact: m.Artifact, TeamID: m.TeamID})
	if err != nil || !reflect.DeepEqual(fresh.Products, m.Products) || fresh.ArtifactHash != m.ArtifactHash || fresh.RunnerHash != m.RunnerHash {
		return m, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	record := contracts.PreparationRecord{PreparationID: id, Parameters: map[string]any{"artifact": m.Artifact, "artifactHash": m.ArtifactHash, "productEntries": m.Products}}
	products := filepath.Join(providers.PreparationDir(p.Registry, record), "products")
	descriptor := filepath.Join(products, filepath.Base(m.Artifact))
	_, statErr := os.Stat(products)
	if errors.Is(statErr, os.ErrNotExist) {
		if _, _, err = providers.FreezeTestProducts(p.Registry, record); err != nil {
			return m, err
		}
		document, err := readTestRun(ctx, m.Artifact)
		if err != nil {
			return m, err
		}
		if err = configureTestRun(document, m.Artifact, ""); err != nil {
			return m, err
		}
		rewriteProductPaths(document, filepath.Dir(m.Artifact), products)
		raw, err := json.Marshal(document)
		if err != nil {
			return m, err
		}
		intermediate := filepath.Join(providers.PreparationDir(p.Registry, record), "runtime-source.json")
		if err = os.WriteFile(intermediate, raw, 0600); err != nil {
			return m, err
		}
		if _, err = providers.Run(ctx, providers.Command{Tool: "plutil", Args: []string{"-convert", "xml1", "-o", descriptor, intermediate}}); err != nil {
			return m, err
		}
	} else if statErr != nil {
		return m, statErr
	}
	// Existing snapshots are only read and compared; an interrupted copy never
	// becomes a replacement selected by a later retry.
	original, err := readTestRun(ctx, m.Artifact)
	if err != nil {
		return m, err
	}
	if err = configureTestRun(original, m.Artifact, ""); err != nil {
		return m, err
	}
	rewriteProductPaths(original, filepath.Dir(m.Artifact), products)
	frozen, err := readTestRun(ctx, descriptor)
	if err != nil || !reflect.DeepEqual(original, frozen) {
		return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_INCOMPLETE")
	}
	entries, err := providers.TestProductPlan(descriptor, frozen)
	if err != nil {
		return m, err
	}
	originals := map[string]providers.ProductEntry{}
	for _, entry := range m.Products {
		originals[entry.Path] = entry
	}
	if len(entries) != len(m.Products) {
		return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_CHANGED")
	}
	for _, entry := range entries {
		expected, ok := originals[entry.Path]
		if !ok {
			return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_CHANGED")
		}
		if entry.Path == filepath.Base(m.Artifact) {
			expected.Hash = entry.Hash
		}
		if entry != expected {
			return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_CHANGED")
		}
	}
	m.FrozenArtifact = descriptor
	m.FrozenProducts = entries
	m.FrozenHash, err = providers.ArtifactHash(descriptor)
	if err != nil {
		return m, err
	}
	return m, p.VerifyRuntimeRecoveryMaterial(ctx, d, m)
}
func (p *Provider) VerifyRuntimeRecoveryMaterial(ctx context.Context, d contracts.Device, m providers.RuntimeRecoveryMaterial) error {
	if m.FrozenArtifact == "" || m.FrozenHash == "" {
		return errors.New("RUNTIME_RECOVERY_FROZEN_SOURCE_REQUIRED")
	}
	fresh, err := p.PlanRuntimeRecoveryMaterial(ctx, d, providers.Preparation{Artifact: m.FrozenArtifact, TeamID: m.TeamID})
	if err != nil || fresh.ArtifactHash != m.FrozenHash || fresh.RunnerHash != m.RunnerHash || !reflect.DeepEqual(fresh.Products, m.FrozenProducts) {
		return errors.New("RUNTIME_RECOVERY_FROZEN_SOURCE_CHANGED")
	}
	return nil
}
func (p *Provider) ShutdownRecoveryRuntime(ctx context.Context, d contracts.Device, expected providers.SimulatorRuntime) error {
	return p.shutdownRecoveryRuntime(ctx, d, expected, p.recoveryReader())
}
func (p *Provider) shutdownRecoveryRuntime(ctx context.Context, d contracts.Device, expected providers.SimulatorRuntime, reader recoveryReader) error {
	state, err := p.inspectRuntime(ctx, d, &expected, reader)
	if err != nil || state.State != "Booted" || state.Instance != expected || !state.RunnerAbsent {
		return errors.New("RUNTIME_RECOVERY_SHUTDOWN_OWNER_CHANGED")
	}
	id, _, _ := iosTarget(d)
	_, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "shutdown", id}, Timeout: 30 * time.Second})
	return err
}
func (p *Provider) BootRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime) error {
	return p.bootRecoveryRuntime(ctx, d, old, p.recoveryReader())
}
func (p *Provider) bootRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime, reader recoveryReader) error {
	state, err := p.inspectRuntime(ctx, d, &old, reader)
	if err != nil || state.State != "Shutdown" || !state.OldInstanceAbsent {
		return errors.New("RUNTIME_RECOVERY_SHUTDOWN_NOT_VERIFIED")
	}
	id, _, _ := iosTarget(d)
	_, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "boot", id}, Timeout: 30 * time.Second})
	if err != nil {
		return err
	}
	// No -b: this only waits for the already-dispatched boot; it cannot
	// initiate another boot after an ambiguous result.
	_, err = reader.run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "bootstatus", id}, Timeout: 90 * time.Second})
	return err
}
