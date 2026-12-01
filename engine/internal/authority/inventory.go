package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var errDeviceFactsBusy = errors.New("DEVICE_FACTS_BUSY")

// Discovery records presence. It never selects a replacement carrier, retires
// a producer, releases ownership or settles a dispatched input.
func (a *Authority) List(ctx context.Context, refresh bool, deviceIDs ...string) ([]contracts.Device, error) {
	if refresh {
		var scope []contracts.Device
		if len(deviceIDs) > 0 {
			var err error
			scope, err = a.inventorySelection(ctx, deviceIDs)
			if err != nil {
				return nil, err
			}
		}
		// Each foreground caller refreshes its own selection. A scoped monitor
		// or another caller's inventory cannot satisfy this request.
		if err := a.discovery.LockContext(ctx); err != nil {
			return nil, err
		}
		err := a.refreshInventory(ctx, scope)
		a.discovery.Unlock()
		if err != nil {
			return nil, err
		}
	}
	if len(deviceIDs) > 0 {
		return a.inventorySelection(ctx, deviceIDs)
	}
	rows, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return nil, err
	}
	result := []contracts.Device{}
	for _, raw := range rows {
		var device contracts.Device
		if err = json.Unmarshal(raw, &device); err != nil {
			return nil, err
		}
		result = append(result, device)
	}
	return result, nil
}

func (a *Authority) inventorySelection(ctx context.Context, deviceIDs []string) ([]contracts.Device, error) {
	devices := make([]contracts.Device, 0, len(deviceIDs))
	for _, id := range deviceIDs {
		device, err := a.Device(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("DEVICE_INVENTORY_SELECTION_NOT_FOUND: %s", id)
		}
		if err != nil {
			return nil, err
		}
		devices = append(devices, device)
	}
	return devices, nil
}

type discoveryResult struct {
	platform string
	report   providers.Discovery
	err      error
}

// A nil scope is an explicit complete refresh. Background observers pass only
// their current owners; unrelated platforms and device history stay untouched.
func (a *Authority) refreshInventory(ctx context.Context, scope []contracts.Device) error {
	platforms := map[string]bool{}
	for _, device := range scope {
		platforms[device.Platform] = true
	}
	results := make(chan discoveryResult, len(a.providers))
	var workers sync.WaitGroup
	for platform, provider := range a.providers {
		if scope != nil && !platforms[platform] {
			continue
		}
		selected := []contracts.Device{}
		for _, device := range scope {
			if device.Platform == platform {
				selected = append(selected, device)
			}
		}
		workers.Add(1)
		go func(platform string, provider providers.Provider, selected []contracts.Device) {
			defer workers.Done()
			bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			report, err := provider.Discover(bounded, selected...)
			results <- discoveryResult{platform, report, err}
		}(platform, provider, selected)
	}
	go func() { workers.Wait(); close(results) }()
	var resultErr error
	for result := range results {
		resultErr = errors.Join(resultErr, a.publishInventory(ctx, result, scope))
	}
	return errors.Join(resultErr, ctx.Err())
}
func (a *Authority) publishInventory(ctx context.Context, result discoveryResult, scope []contracts.Device) error {
	known := scope
	var err error
	if scope == nil {
		known, err = a.List(ctx, false)
		if err != nil {
			return err
		}
	}
	groups := map[string][]contracts.Device{}
	for _, found := range result.report.Devices {
		if found.Platform != result.platform || found.PlatformIdentityRef == "" {
			result.report.Failures = append(result.report.Failures, providers.DiscoveryFailure{Kind: "unknown", DebugTarget: found.DebugTarget, Code: "INVENTORY_IDENTITY_UNCONFIRMED"})
			continue
		}
		groups[found.PlatformIdentityRef] = append(groups[found.PlatformIdentityRef], found)
	}
	var publishErr error
	for _, device := range known {
		if device.Platform != result.platform {
			continue
		}
		found := groups[device.PlatformIdentityRef]
		delete(groups, device.PlatformIdentityRef)
		var uncertain error
		if len(found) == 0 {
			uncertain = inventoryUncertainty(device, result)
		}
		publishErr = errors.Join(publishErr, a.updateInventoryDevice(ctx, device.DeviceID, found, uncertain))
	}
	if scope != nil {
		return publishErr
	}
	publishErr = errors.Join(publishErr, a.publishDiscoveryCandidates(ctx, result))
	for _, found := range groups {
		if len(found) == 0 {
			continue
		}
		device := found[0]
		kind, kindErr := inventoryGroupKind(device.Kind, found)
		if kindErr != nil {
			publishErr = errors.Join(publishErr, kindErr)
			continue
		}
		device.Kind = kind
		if device.DeviceID == "" {
			device.DeviceID = stableDeviceID(device.Platform, device.PlatformIdentityRef)
		}
		lock := a.lane(device.DeviceID)
		if !lock.TryLock() {
			publishErr = errors.Join(publishErr, errDeviceFactsBusy)
			continue
		}
		var exists contracts.Device
		_, readErr := a.Store.Get(ctx, "device", device.DeviceID, &exists)
		if !errors.Is(readErr, store.ErrNotFound) {
			lock.Unlock()
			if readErr != nil {
				publishErr = errors.Join(publishErr, readErr)
			}
			continue
		}
		var alias map[string]string
		if _, aliasErr := a.Store.Get(ctx, "device_alias", device.DeviceID, &alias); aliasErr == nil {
			device.Alias = alias["alias"]
		} else if !errors.Is(aliasErr, store.ErrNotFound) {
			lock.Unlock()
			publishErr = errors.Join(publishErr, aliasErr)
			continue
		}
		device.Presence = presenceFor(found, nil)
		if device.Readiness == nil {
			device.Readiness = map[string]contracts.Readiness{}
		}
		updateAndroidDebugReadiness(&device, found, nil)
		if device.Capabilities == nil {
			device.Capabilities = map[string]contracts.Capability{}
		}
		device.Control = contracts.DeviceControl{Status: "disconnected", Basis: "native executor has not been prepared", CheckedAt: store.Now()}
		ensureDeviceEpoch(&device)
		err = a.saveDeviceFacts(ctx, device, nil, "device.presence_changed")
		lock.Unlock()
		publishErr = errors.Join(publishErr, err)
	}
	return publishErr
}

func stableDeviceID(platform, identityRef string) string {
	return "device_" + digest.Hash([]byte(platform + ":" + identityRef))[:32]
}

// Runtime kind belongs to the canonical hardware, not its selected carrier.
// Unknown observations supply no kind evidence and cannot erase a known kind.
func inventoryGroupKind(kind string, found []contracts.Device) (string, error) {
	for _, d := range found {
		if d.Kind == "" || d.Kind == "unknown" {
			continue
		}
		if kind != "" && kind != "unknown" && kind != d.Kind {
			return "", errors.New("INVENTORY_RUNTIME_KIND_CONFLICT")
		}
		kind = d.Kind
	}
	return kind, nil
}

func presenceFor(found []contracts.Device, discoveryErr error) contracts.DevicePresence {
	presence := contracts.DevicePresence{Status: "present", CheckedAt: store.Now(), Basis: "official platform inventory observed this hardware", Carriers: []contracts.DeviceCarrier{}}
	if discoveryErr != nil {
		presence.Status = "unknown"
		presence.Basis = "platform inventory temporarily unavailable: " + strings.Join(providers.FailureCodes(discoveryErr), ", ")
		return presence
	}
	if len(found) == 0 {
		presence.Status = "absent"
		presence.Basis = "successful platform enumeration did not contain this hardware"
		return presence
	}
	if len(found) == 1 && found[0].Presence.Basis != "" {
		presence.Basis = found[0].Presence.Basis
	}
	seen := map[string]bool{}
	for _, d := range found {
		if d.DebugTarget == "" || seen[d.DebugTarget] {
			continue
		}
		seen[d.DebugTarget] = true
		state := "available"
		if d.Readiness["debug"].Status == "needs_setup" {
			state = "needs_setup"
		}
		kind := "unknown"
		for _, carrier := range d.Presence.Carriers {
			if carrier.DebugTarget == d.DebugTarget {
				kind, state = carrier.Kind, carrier.State
			}
		}
		presence.Carriers = append(presence.Carriers, contracts.DeviceCarrier{DebugTarget: d.DebugTarget, Kind: kind, State: state})
	}
	sort.Slice(presence.Carriers, func(i, j int) bool { return presence.Carriers[i].DebugTarget < presence.Carriers[j].DebugTarget })
	return presence
}
func (a *Authority) updateInventoryDevice(ctx context.Context, id string, found []contracts.Device, discoveryErr error) error {
	lock := a.lane(id)
	if !lock.TryLock() {
		return errDeviceFactsBusy
	}
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", id, &current)
	if err != nil {
		return err
	}
	for _, d := range found {
		if d.PlatformIdentityRef != current.PlatformIdentityRef || d.Platform != current.Platform {
			return errors.New("INVENTORY_PLATFORM_IDENTITY_CONFLICT")
		}
	}
	current.Presence = presenceFor(found, discoveryErr)
	if current.Presence.Status == "absent" {
		return a.deleteInventoryDevice(ctx, current, revision)
	}
	ensureDeviceEpoch(&current)
	publishLiveIdentity(&current, found)
	updateAndroidDebugReadiness(&current, found, discoveryErr)
	kind, kindErr := inventoryGroupKind(current.Kind, found)
	if kindErr != nil {
		current.Control.Status = "disconnected"
		current.Control.Basis = "runtime kind changed; explicit preparation required"
		current.Presence.Status = "unknown"
		current.Presence.Basis = "conflicting runtime kind for the same stable identity"
		return errors.Join(kindErr, a.saveDeviceFacts(ctx, current, &revision, "device.presence_changed"))
	}
	current.Kind = kind
	// Neither a new USB alias nor a failed enumeration changes the pinned
	// control binding. A live Wi-Fi executor can survive a missing USB carrier.
	for _, d := range found {
		if len(d.Architectures) > 0 {
			current.Architectures = d.Architectures
		}
		if d.Model != "" {
			current.Model = d.Model
		}
		if d.OSVersion != "" && current.OSVersion != "" && d.OSVersion != current.OSVersion {
			current.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "platform inventory observed a changed OS; explicit recovery required"}
			for name, capability := range current.Capabilities {
				capability.Status = "needs_setup"
				capability.Basis = "OS changed"
				current.Capabilities[name] = capability
			}
		}
		if d.OSVersion != "" {
			current.OSVersion = d.OSVersion
		}
	}
	return a.saveDeviceFacts(ctx, current, &revision, "device.presence_changed")
}

// Epoch scopes a native binding to the device runtime that created it. A row
// persisted without one cannot own a hold or preparation, so the next
// discovery observation restores the initial epoch.
func ensureDeviceEpoch(device *contracts.Device) {
	if device.Epoch == "" {
		device.Epoch = "1"
	}
}

// Startup reset clears the live identity a present row needs before any
// preparation can run. Discovery republishes it from the carriers it just
// observed. The stable device id, platform identity and alias stay untouched;
// an established connection keeps its pinned carrier when enumeration observes
// it through another alias.
func publishLiveIdentity(device *contracts.Device, found []contracts.Device) {
	carrier := ""
	for _, d := range found {
		if d.DebugTarget == "" {
			continue
		}
		if d.DebugTarget == device.DebugTarget {
			carrier = d.DebugTarget
			break
		}
		if carrier == "" || d.DebugTarget < carrier {
			carrier = d.DebugTarget
		}
	}
	if carrier == "" {
		return
	}
	if device.DebugTarget != carrier {
		if device.DebugTarget != "" && (device.SessionID != "" || device.PreparationID != "") {
			// A live native binding owns its pinned carrier. Another carrier of
			// the same hardware neither replaces it nor supplies its generation.
			return
		}
		device.DebugTarget = carrier
		device.ConnectionGeneration = ""
	}
	for _, d := range found {
		if d.DebugTarget != carrier {
			continue
		}
		if d.BootIdentity != "" {
			device.BootIdentity = d.BootIdentity
		}
		if d.ConnectionGeneration != "" {
			device.ConnectionGeneration = d.ConnectionGeneration
		}
	}
}

func (a *Authority) deleteInventoryDevice(ctx context.Context, device contracts.Device, revision int64) error {
	rows, err := a.Store.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	scopes := []string{}
	for _, raw := range rows {
		var workspace contracts.Workspace
		if err = json.Unmarshal(raw, &workspace); err != nil {
			return err
		}
		scopes = append(scopes, workspace.WorkspaceID)
	}
	now, proof := store.Now(), "device-disconnected:"+device.DeviceID
	docs := []store.Doc{}
	released := map[string]bool{}
	releaseHold := func(id string) error {
		if id == "" || released[id] {
			return nil
		}
		released[id] = true
		var hold contracts.Hold
		holdRevision, err := a.Store.Get(ctx, "hold", id, &hold)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		hold.State, hold.ReleaseProof = "released", proof
		docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: hold.WorkspaceID, Value: hold, Expected: &holdRevision})
		var closure contracts.ResourceClosure
		closureRevision, closureErr := a.Store.GetInWorkspace(ctx, "closure", hold.HoldID, hold.WorkspaceID, &closure)
		if closureErr == nil {
			closure.Status, closure.ProofRef, closure.Reason = "closed", hold.ReleaseProof, "DEVICE_DISCONNECTED"
			docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: hold.WorkspaceID, Value: closure, Expected: &closureRevision})
		} else if errors.Is(closureErr, store.ErrNotFound) {
			closure = contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: hold.OwnerKind, OwnerID: hold.OwnerID, DeviceID: hold.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: hold.ReleaseProof, Reason: "DEVICE_DISCONNECTED"}
			docs = append(docs, store.Doc{Kind: "closure", ID: hold.HoldID, Workspace: hold.WorkspaceID, Value: closure, CreateOnly: true})
		} else {
			return closureErr
		}
		return nil
	}
	if err = releaseHold(device.HoldID); err != nil {
		return err
	}
	operations, err := a.Store.List(ctx, "app_operation", "")
	if err != nil {
		return err
	}
	for _, raw := range operations {
		var operation contracts.AppOperation
		if err = json.Unmarshal(raw, &operation); err != nil {
			return err
		}
		if operation.DeviceID != device.DeviceID || operation.State != "preparing" && operation.State != "dispatching" && operation.State != "unknown" {
			continue
		}
		operation.State, operation.ErrorCode, operation.Resolution = "failed", "DEVICE_DISCONNECTED", "terminal_error"
		operation.Proof, operation.UpdatedAt = "failed:DEVICE_DISCONNECTED", now
		operationRevision, err := a.Store.GetInWorkspace(ctx, "app_operation", operation.OperationID, operation.WorkspaceID, &contracts.AppOperation{})
		if err != nil {
			return err
		}
		docs = append(docs, store.Doc{Kind: "app_operation", ID: operation.OperationID, Workspace: operation.WorkspaceID, Value: operation, Expected: &operationRevision})
		if err = releaseHold(operation.HoldID); err != nil {
			return err
		}
		var closure contracts.ResourceClosure
		closureRevision, closureErr := a.Store.GetInWorkspace(ctx, "closure", operation.OperationID, operation.WorkspaceID, &closure)
		if closureErr == nil {
			closure.Status, closure.ProofRef, closure.Reason = "closed", operation.Proof, operation.ErrorCode
			docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: operation.WorkspaceID, Value: closure, Expected: &closureRevision})
		} else if errors.Is(closureErr, store.ErrNotFound) {
			closure = contracts.ResourceClosure{ResourceID: operation.OperationID, Kind: "app_operation", OwnerScope: "management", OwnerID: operation.OperationID, DeviceID: operation.DeviceID, Critical: true, Status: "closed", ProofRef: operation.Proof, Reason: operation.ErrorCode}
			docs = append(docs, store.Doc{Kind: "closure", ID: operation.OperationID, Workspace: operation.WorkspaceID, Value: closure, CreateOnly: true})
		} else {
			return closureErr
		}
	}
	inputs, err := a.Store.List(ctx, "input", "")
	if err != nil {
		return err
	}
	for _, raw := range inputs {
		var input contracts.NativeInput
		if err = json.Unmarshal(raw, &input); err != nil {
			return err
		}
		if input.DeviceID != device.DeviceID || input.Settlement != "running" && input.Settlement != "interrupted" {
			continue
		}
		input.Settlement, input.ErrorCode, input.FinishedAt = "settled_error", "DEVICE_DISCONNECTED", now
		var hold contracts.Hold
		if _, err = a.Store.Get(ctx, "hold", input.HoldID, &hold); err != nil {
			return err
		}
		inputRevision, err := a.Store.GetInWorkspace(ctx, "input", input.InputID, hold.WorkspaceID, &contracts.NativeInput{})
		if err != nil {
			return err
		}
		docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Value: input, Expected: &inputRevision})
	}
	device.HoldID, device.ActiveInputID = "", ""
	docs = append(docs, store.Doc{Kind: "device", ID: device.DeviceID, Delete: true, Expected: &revision})
	return a.Store.BatchEvents(ctx, docs, "device.presence_changed", device.DeviceID, map[string]any{"reason": "DEVICE_DISCONNECTED"}, scopes)
}

// Android discovery reports debug-command health separately from the saved
// identity and native session. An inventory failure supersedes stale debug
// readiness but cannot select a new carrier or change input admission.
func updateAndroidDebugReadiness(device *contracts.Device, found []contracts.Device, discoveryErr error) {
	if device.Platform != "android" {
		return
	}
	debug := contracts.Readiness{Status: "unknown", Basis: "registered ADB carrier was not confirmed during this refresh"}
	switch {
	case discoveryErr != nil:
		debug.Basis = strings.Join(providers.FailureCodes(discoveryErr), ", ")
		if debug.Basis == "ANDROID_DEBUG_COMMAND_TIMEOUT" || debug.Basis == "ANDROID_DEBUG_TARGET_NOT_READY" {
			debug.Status = "unavailable"
		}
	case len(found) == 0:
		debug.Status, debug.Basis = "offline", "ADB inventory did not contain this device"
	default:
		for _, observed := range found {
			if observed.DebugTarget == device.DebugTarget && observed.Readiness["debug"].Status != "" {
				debug = observed.Readiness["debug"]
				break
			}
		}
	}
	debug.CheckedAt = device.Presence.CheckedAt
	if device.Readiness == nil {
		device.Readiness = map[string]contracts.Readiness{}
	}
	device.Readiness["debug"] = debug
}

func (a *Authority) saveDeviceFacts(ctx context.Context, device contracts.Device, revision *int64, event string) error {
	rows, err := a.Store.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	scopes := []string{}
	for _, raw := range rows {
		var w contracts.Workspace
		if err = json.Unmarshal(raw, &w); err != nil {
			return err
		}
		scopes = append(scopes, w.WorkspaceID)
	}
	return a.Store.BatchEvents(ctx, []store.Doc{{Kind: "device", ID: device.DeviceID, Value: device, Expected: revision}}, event, device.DeviceID, nil, scopes)
}

// Absence is established by a complete inventory of this runtime, never by an
// unrelated source failure or a candidate whose stable identity is unknown.
func inventoryUncertainty(device contracts.Device, result discoveryResult) error {
	if result.err != nil {
		return result.err
	}
	complete := false
	for _, kind := range result.report.CompletedKinds {
		if kind == device.Kind || device.Kind == "" && kind == "unknown" {
			complete = true
		}
	}
	if !complete {
		return errors.New("RUNTIME_INVENTORY_UNCONFIRMED")
	}
	var possible error
	for _, failure := range result.report.Failures {
		if failure.DebugTarget == "" && (failure.Kind == device.Kind || failure.Kind == "unknown") {
			if possible == nil {
				possible = errors.New(failure.Code)
			}
			continue
		}
		if failure.DebugTarget != "" {
			if failure.DebugTarget == device.DebugTarget {
				return errors.New(failure.Code)
			}
			for _, carrier := range device.Presence.Carriers {
				if carrier.DebugTarget == failure.DebugTarget {
					return errors.New(failure.Code)
				}
			}
			if failure.Kind == "unknown" && possible == nil {
				possible = errors.New(failure.Code)
			}
		}
	}
	return possible
}
func (a *Authority) publishDiscoveryCandidates(ctx context.Context, result discoveryResult) error {
	failures := result.report.Failures
	if result.err != nil {
		failures = append(failures, providers.DiscoveryFailure{Kind: "unknown", Code: "PLATFORM_INVENTORY_UNAVAILABLE"})
	}
	rows, err := a.Store.List(ctx, "discovery_candidate", "")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, failure := range failures {
		kind := failure.Kind
		if kind == "" {
			kind = "unknown"
		}
		id := digest.Hash([]byte(result.platform + ":" + kind + ":" + failure.DebugTarget))
		wanted[id] = true
		candidate := contracts.DiscoveryCandidate{CandidateID: id, Platform: result.platform, Kind: kind, DebugTarget: failure.DebugTarget, Code: failure.Code, CheckedAt: store.Now()}
		if err := a.Store.Put(ctx, "discovery_candidate", id, "", candidate); err != nil {
			return err
		}
	}
	for _, raw := range rows {
		var prior contracts.DiscoveryCandidate
		if err := contracts.DecodeJSON(raw, &prior); err != nil {
			return err
		}
		if prior.Platform == result.platform && !wanted[prior.CandidateID] {
			if _, err := a.Store.DB.ExecContext(ctx, "DELETE FROM docs WHERE kind='discovery_candidate' AND id=?", prior.CandidateID); err != nil {
				return err
			}
		}
	}
	return nil
}
