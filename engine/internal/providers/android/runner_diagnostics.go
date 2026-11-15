package android

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const nativePreclosePhase = "after_source_guard_before_native_transport_close"

type nativePrecloseDiagnostic struct {
	Owner           nativeProcessOwner `json:"owner"`
	Phase           string             `json:"phase"`
	ObservedAt      string             `json:"observedAt"`
	PID             string             `json:"pid,omitempty"`
	UID             string             `json:"uid,omitempty"`
	StartTicks      string             `json:"startTicks,omitempty"`
	SourceSessionID string             `json:"sourceSessionId,omitempty"`
	Frozen          *bool              `json:"frozen,omitempty"`
	Unavailable     []string           `json:"unavailable,omitempty"`
}

// A transport-only preparation cannot adopt another preparation's process.
func diagnosticNativeProcess(r contracts.PreparationRecord) (nativeProcessIdentity, error) {
	var process nativeProcessIdentity
	owned := false
	for _, resource := range r.Resources {
		if resource.ResourceID == r.PreparationID+":android_native_process" && resource.Kind == "android_native_process" && resource.OwnerID == r.PreparationID && resource.OwnerScope == "studio" && resource.DeviceID == r.DeviceID {
			owned = true
		}
	}
	if !owned {
		return process, errors.New("ANDROID_NATIVE_DIAGNOSTIC_SOURCE_UNAVAILABLE")
	}
	raw, err := json.Marshal(r.BindingProof["androidNativeProcess"])
	if err != nil || contracts.DecodeJSON(raw, &process) != nil ||
		process.PreparationID != r.PreparationID || process.PreparationID != providers.BindingString(r, "configurationPreparationId") ||
		process.DeviceID != r.DeviceID || process.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		process.BootIdentity != providers.BindingString(r, "androidNativeBootIdentity") || !bootUUID.MatchString(process.BootIdentity) ||
		process.UserID != providers.BindingString(r, "androidUserId") || !canonicalDecimal(process.UserID, 32, false) ||
		!canonicalDecimal(process.PID, 32, true) || !canonicalDecimal(process.UID, 32, true) || !canonicalDecimal(process.StartTicks, 64, true) ||
		process.SessionID == "" || process.Endpoint != providers.BindingString(r, "endpoint") {
		return process, errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	uid, _ := strconv.ParseUint(process.UID, 10, 32)
	user, _ := strconv.ParseUint(process.UserID, 10, 32)
	if _, err := nativeServiceURL(process.Endpoint); err != nil || uid/100000 != user {
		return process, errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	return process, nil
}

func (p *Provider) sampleNativePreclose(ctx context.Context, r contracts.PreparationRecord, diagnostic *nativePrecloseDiagnostic) error {
	var intent nativeProcessOwner
	if err := readNativeReceipt(p.nativeReceiptPath(r, "intent"), &intent); err != nil || intent != diagnostic.Owner {
		return errors.New("ANDROID_NATIVE_PROCESS_OWNER_UNCONFIRMED")
	}
	process, err := diagnosticNativeProcess(r)
	if err != nil {
		return err
	}
	diagnostic.PID, diagnostic.UID, diagnostic.StartTicks, diagnostic.SourceSessionID = process.PID, process.UID, process.StartTicks, process.SessionID
	transport, err := p.verifiedPreparationTransport(ctx, r)
	if err != nil {
		return err
	}
	processes, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return err
	}
	matched := false
	for _, current := range processes {
		if current.pid == process.PID && current.uid == process.UID && current.name == "dev.vilox.mobile" {
			matched = true
		}
	}
	if !matched {
		return errors.New("ANDROID_NATIVE_PROCESS_IDENTITY_CHANGED_OR_UNCONFIRMED")
	}
	frozen, err := p.observeNativeProcessFrozen(ctx, r, transport, process)
	if err != nil {
		return err
	}
	diagnostic.Frozen = &frozen
	return nil
}

// Diagnostics never authorize or prevent the original resource retirement.
func (p *Provider) recordNativePrecloseDiagnostic(ctx context.Context, r contracts.PreparationRecord) {
	path := p.nativeReceiptPath(r, "preclose")
	var existing nativePrecloseDiagnostic
	err := readNativeReceipt(path, &existing)
	if err == nil && existing.Owner == nativeOwner(r) && existing.Phase == nativePreclosePhase {
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		diagnostic := nativePrecloseDiagnostic{Owner: nativeOwner(r), Phase: nativePreclosePhase, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		sampling, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if sampleErr := p.sampleNativePreclose(sampling, r, &diagnostic); sampleErr != nil {
			diagnostic.Unavailable = providers.FailureCodes(sampleErr)
		}
		err = writeNativeReceipt(path, diagnostic)
	} else if err == nil {
		err = errors.New("ANDROID_NATIVE_DIAGNOSTIC_OWNER_MISMATCH")
	}
	if err != nil {
		slog.WarnContext(ctx, "Native preclose diagnostic unavailable", "deviceId", r.DeviceID, "preparationId", r.PreparationID, "causes", providers.FailureCodes(err))
	}
}

func (p *Provider) InspectPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	var result providers.PreparationDiagnostics
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if resource.Kind != "private_material" || resource.ResourceID != r.PreparationID+":private_material" || resource.OwnerID != r.PreparationID || resource.OwnerScope != "studio" || resource.DeviceID != r.DeviceID {
		return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	for _, original := range r.Resources {
		if original.Kind == "private_material" {
			continue
		}
		if original.OwnerID != r.PreparationID || original.OwnerScope != "studio" || original.DeviceID != r.DeviceID {
			return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
		}
		if original.Status != "closed" || original.ProofRef == "" {
			return result, errors.New("ANDROID_NATIVE_DIAGNOSTIC_PRODUCER_NOT_RETIRED")
		}
	}
	var diagnostic nativePrecloseDiagnostic
	err := readNativeReceipt(p.nativeReceiptPath(r, "preclose"), &diagnostic)
	if err == nil && (diagnostic.Owner != nativeOwner(r) || diagnostic.Phase != nativePreclosePhase || diagnostic.ObservedAt == "") {
		err = errors.New("ANDROID_NATIVE_DIAGNOSTIC_OWNER_MISMATCH")
	}
	if err != nil {
		diagnostic = nativePrecloseDiagnostic{Owner: nativeOwner(r), Phase: nativePreclosePhase, Unavailable: append([]string{"ANDROID_NATIVE_DIAGNOSTIC_SNAPSHOT_UNAVAILABLE"}, providers.FailureCodes(err)...)}
	}
	raw, err := json.Marshal(diagnostic)
	if err != nil {
		return result, err
	}
	// Only the independent resource proofs above establish ProducerClosed.
	result.ProducerClosed = true
	result.Items = []providers.PreparationDiagnostic{{Kind: "android-native-preclose-diagnostic", Bytes: raw, Metadata: map[string]string{"preparationId": r.PreparationID, "deviceId": r.DeviceID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": providers.ProcessKey(r)}}}
	return result, nil
}
