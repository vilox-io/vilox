package netplane

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// A human network.close may retire an uncertain original source independently.
// The original Pending/configure remains in the record, with unknown outcome.
// Stop/remove intents and successor absence observations have their own proof;
// neither supplies a completion for that original operation.
type iosSimulatorSourceRetirement struct {
	ID                       string
	OriginalPending          string
	OriginalConfigureOutcome string
	InitialConfiguration     iossimcapture.Configuration
	ProducerBefore           iossimcapture.ControllerRetirementProof
	ProducerAfter            *iossimcapture.ControllerRetirementProof
	Pending                  string
	StopResult               *iossimcapture.Status
	RemoveResult             *iossimcapture.Status
	StopConfirmed            bool
	RemoveConfirmed          bool
	ManagerAbsent            bool
	DetachedConfiguration    *iosSimulatorDetachedConfiguration
}

// The current component can observe global absence without settling the original
// component. The original writer identity and unknown operation remain intact.
type iosSimulatorDetachedConfiguration struct {
	Observer              iossimcapture.Component
	OriginalComponent     string
	OriginalOperationHash string
	ProducerBefore        iosSimulatorConfigureProducerObservation
	ProducerAfter         iosSimulatorConfigureProducerObservation
	ConfigurationBefore   iossimcapture.Status
	ConfigurationAfter    iossimcapture.Status
}

type iosSimulatorConfigureProducerObservation struct {
	ObservedAt    string
	HostBoot      string
	ProcessAbsent bool
	Process       *providers.RuntimeProcessIdentity
}

func observeIOSSimulatorConfigureRetired(ctx context.Context, operation iossimcapture.ConfigureOperation) (iosSimulatorConfigureProducerObservation, error) {
	var observation iosSimulatorConfigureProducerObservation
	if err := ctx.Err(); err != nil {
		return observation, err
	}
	if operation.Process == nil || operation.HostBoot == "" {
		return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_PROCESS_UNCONFIRMED")
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return observation, err
	}
	observation.HostBoot = boot
	if boot == operation.HostBoot {
		process, alive, err := providers.ReadRuntimeProcess(operation.Process.PID)
		if err != nil {
			return observation, err
		}
		if alive {
			observation.Process = &process
			if process == *operation.Process {
				return observation, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_PRODUCER_STILL_ACTIVE")
			}
		} else {
			observation.ProcessAbsent = true
		}
	}
	finalBoot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return observation, err
	}
	if finalBoot != boot {
		return observation, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_HOST_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return observation, err
	}
	observation.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return observation, nil
}

func iosSimulatorConfigureProducerRetired(operation iossimcapture.ConfigureOperation, observation iosSimulatorConfigureProducerObservation) bool {
	return operation.Process != nil && operation.HostBoot != "" && observation.HostBoot != "" && observation.ObservedAt != "" &&
		(observation.HostBoot != operation.HostBoot || observation.ProcessAbsent || observation.Process != nil && *observation.Process != *operation.Process)
}

func iosSimulatorDetachedConfigurationRetired(r iosSimulatorCaptureRecord) bool {
	q := r.SourceRetirement
	if q == nil || q.DetachedConfiguration == nil || r.ConfigureOperation == nil {
		return false
	}
	p := q.DetachedConfiguration
	return r.Pending == "configure" && q.ID != "" && q.OriginalPending == r.Pending && q.OriginalConfigureOutcome == "unknown" &&
		p.OriginalComponent == r.Component.Identity && p.Observer.Identity != "" &&
		p.OriginalOperationHash == captureHash(*r.ConfigureOperation) && r.ConfigureOperation.BuildIdentity == r.Component.Identity &&
		r.ConfigureOperation.ConfigurationHash == captureHash(r.Configuration) &&
		r.ConfigureOperation.SessionID == r.SessionID && r.ConfigureOperation.CaptureID == r.ID && r.ConfigureOperation.Generation == r.Configuration.Generation &&
		p.ConfigurationBefore.BuildIdentity == p.Observer.Identity && !p.ConfigurationBefore.InstalledConfiguration && p.ConfigurationBefore.Provider == nil &&
		p.ConfigurationAfter.BuildIdentity == p.Observer.Identity && !p.ConfigurationAfter.InstalledConfiguration && p.ConfigurationAfter.Provider == nil &&
		p.ProducerBefore.HostBoot == p.ProducerAfter.HostBoot &&
		iosSimulatorConfigureProducerRetired(*r.ConfigureOperation, p.ProducerBefore) && iosSimulatorConfigureProducerRetired(*r.ConfigureOperation, p.ProducerAfter)
}

// Called with the operation mutex and durable singleton owner retained. Only
// read-only status/process observations occur; no old effect is replayed.
func (n *Netplane) retireAbsentIOSSimulatorSource(ctx context.Context, s Session, r iosSimulatorCaptureRecord, observer iossimcapture.Component, allowAdmission bool) (iosSimulatorCaptureRecord, error) {
	if s.Owner.Kind != "manual" || r.Pending != "configure" || r.ConfigureOperation == nil ||
		r.ConfigureOperation.BuildIdentity != r.Component.Identity || r.ConfigureOperation.ConfigurationHash != captureHash(r.Configuration) ||
		r.ConfigureOperation.SessionID != r.SessionID || r.ConfigureOperation.CaptureID != r.ID || r.ConfigureOperation.Generation != r.Configuration.Generation {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_RETIREMENT_NOT_ADMISSIBLE")
	}
	var owner iosSimulatorOwner
	if _, err := n.DB.Get(ctx, "ios_simulator_capture_owner", iosSimulatorOwnerID, &owner); err != nil {
		return r, err
	}
	if owner.CaptureID != r.ID || owner.WorkspaceID != r.WorkspaceID || owner.SessionID != r.SessionID {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_OWNER_CHANGED")
	}
	if r.SourceRetirement == nil && !allowAdmission {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_EXPLICIT_SOURCE_CLOSE_REQUIRED")
	}
	if r.SourceRetirement != nil && r.SourceRetirement.DetachedConfiguration == nil {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_OWNER_CHANGED")
	}
	before, err := observeIOSSimulatorConfigureRetired(ctx, *r.ConfigureOperation)
	if err != nil {
		return r, err
	}
	first, err := observer.ObserveConfigurationAbsent(ctx)
	if err != nil {
		return r, err
	}
	last, err := observer.ObserveConfigurationAbsent(ctx)
	if err != nil {
		return r, err
	}
	after, err := observeIOSSimulatorConfigureRetired(ctx, *r.ConfigureOperation)
	if err != nil {
		return r, err
	}
	if before.HostBoot != after.HostBoot {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_HOST_CHANGED")
	}
	if err := n.iosSimulatorSourceGap(ctx, &r, "ios_simulator_detached_configuration_unread_tail"); err != nil {
		return r, err
	}
	if r.SourceRetirement == nil {
		r.SourceRetirement = &iosSimulatorSourceRetirement{ID: store.ID("ios_simulator_retirement"), OriginalPending: r.Pending, OriginalConfigureOutcome: "unknown"}
	}
	r.SourceRetirement.DetachedConfiguration = &iosSimulatorDetachedConfiguration{Observer: observer, OriginalComponent: r.Component.Identity, OriginalOperationHash: captureHash(*r.ConfigureOperation), ProducerBefore: before, ProducerAfter: after, ConfigurationBefore: first, ConfigurationAfter: last}
	if !iosSimulatorDetachedConfigurationRetired(r) {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	if err := n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_confirmed"); err != nil {
		return r, err
	}
	return r, nil
}

func iosSimulatorSourceRetired(r iosSimulatorCaptureRecord) bool {
	if iosSimulatorDetachedConfigurationRetired(r) {
		return true
	}
	q := r.SourceRetirement
	return r.Pending == "configure" && q != nil && q.OriginalPending == "configure" && q.OriginalConfigureOutcome == "unknown" &&
		q.ProducerBefore.NoController && q.ProducerAfter != nil && q.ProducerAfter.NoController &&
		q.ID != "" && q.ProducerBefore.Scanned > 0 && q.ProducerAfter.Scanned > 0 &&
		q.ProducerBefore.HostBoot == q.ProducerAfter.HostBoot && q.ProducerBefore.Executable == q.ProducerAfter.Executable &&
		q.ProducerBefore.UID == q.ProducerAfter.UID && q.ProducerBefore.BuildIdentity == r.Component.Identity && q.ProducerAfter.BuildIdentity == r.Component.Identity &&
		sameIOSSimulatorPublicConfiguration(q.InitialConfiguration, r.Configuration) &&
		q.Pending == "" && q.StopConfirmed && q.RemoveConfirmed && q.ManagerAbsent
}

func (n *Netplane) saveIOSSimulatorRetirement(ctx context.Context, r *iosSimulatorCaptureRecord, event string) error {
	var current iosSimulatorCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "ios_simulator_capture", r.ID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.SessionID != r.SessionID || current.DeviceID != r.DeviceID || current.ScopeHash != r.ScopeHash || current.Pending != "configure" || captureHash(current.Configuration) != captureHash(r.Configuration) {
		return errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_OWNER_CHANGED")
	}
	if current.SourceRetirement != nil && current.SourceRetirement.ID != r.SourceRetirement.ID {
		return errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_OWNER_CHANGED")
	}
	if r.SourceRetirement.DetachedConfiguration != nil && (captureHash(current.Component) != captureHash(r.Component) || captureHash(current.ConfigureOperation) != captureHash(r.ConfigureOperation)) {
		return errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_OWNER_CHANGED")
	}
	data := map[string]any{"captureSourceId": r.ID, "bindingId": r.Configuration.Generation, "retirementId": r.SourceRetirement.ID, "originalConfigureOutcome": "unknown"}
	if event == "network.capture_gap" {
		data["reason"] = "ios_simulator_unknown_configure_source_retirement"
		data["captureSourceRetired"] = false
	}
	return n.DB.Batch(ctx, []store.Doc{{Kind: "ios_simulator_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: *r, Expected: &revision}}, event, r.Configuration.Generation, data)
}

// Called only with iosSimulatorOperation held. An absent manager is sufficient
// only after a separately admitted exact-owner removal, never at admission.
func (n *Netplane) retireUnknownIOSSimulatorSource(ctx context.Context, s Session, r iosSimulatorCaptureRecord, allowAdmission bool) (iosSimulatorCaptureRecord, error) {
	if r.Pending != "configure" || r.ConfigureOperation != nil || s.Owner.Kind != "manual" {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_RETIREMENT_NOT_ADMISSIBLE")
	}
	var owner iosSimulatorOwner
	if _, err := n.DB.Get(ctx, "ios_simulator_capture_owner", iosSimulatorOwnerID, &owner); err != nil {
		return r, err
	}
	if owner.CaptureID != r.ID || owner.WorkspaceID != r.WorkspaceID || owner.SessionID != r.SessionID {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_OWNER_CHANGED")
	}
	if r.SourceRetirement == nil {
		if !allowAdmission {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_EXPLICIT_SOURCE_CLOSE_REQUIRED")
		}
		status, err := r.Component.Run(ctx, nil, "status")
		if err != nil {
			return r, err
		}
		if !status.InstalledConfiguration || !sameIOSSimulatorPublicConfiguration(status.Configuration, r.Configuration) {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_SAVED_OWNER_REQUIRED")
		}
		producer, err := r.Component.ObserveControllerRetired(ctx)
		if err != nil {
			return r, err
		}
		initial := status.Configuration
		initial.IngressToken = ""
		r.SourceRetirement = &iosSimulatorSourceRetirement{ID: store.ID("ios_simulator_retirement"), OriginalPending: r.Pending, OriginalConfigureOutcome: "unknown", InitialConfiguration: initial, ProducerBefore: producer}
		r.LostEvents = true
		if err = n.saveIOSSimulatorRetirement(ctx, &r, "network.capture_gap"); err != nil {
			return r, err
		}
	}
	q := r.SourceRetirement
	// Reconcile the original stop/remove intent before deciding another action.
	// No effectful command is repeated after a lost completion.
	if q.Pending != "" {
		if _, err := r.Component.ObserveControllerRetired(ctx); err != nil {
			return r, err
		}
		status, err := r.Component.Run(ctx, nil, "status")
		if err != nil {
			return r, err
		}
		switch q.Pending {
		case "stop":
			if !status.InstalledConfiguration || !sameIOSSimulatorPublicConfiguration(status.Configuration, q.InitialConfiguration) || status.Status != 1 {
				return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_STOP_UNCONFIRMED")
			}
			q.StopConfirmed = true
		case "remove":
			if status.InstalledConfiguration {
				return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_REMOVE_UNCONFIRMED")
			}
			q.RemoveConfirmed, q.ManagerAbsent = true, true
		default:
			return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_OPERATION_INVALID")
		}
		q.Pending = ""
		if err = n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_reconciled"); err != nil {
			return r, err
		}
	}
	if !q.StopConfirmed {
		q.Pending = "stop"
		if err := n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_stop_intent"); err != nil {
			return r, err
		}
		result, err := n.stopIOSSimulatorSource(ctx, &r)
		if err != nil {
			return r, err
		}
		q.StopResult = &result
		// Status is read independently, including when the stop completion returned.
		status, err := r.Component.Run(ctx, nil, "status")
		if err != nil {
			return r, err
		}
		if !status.InstalledConfiguration || !sameIOSSimulatorPublicConfiguration(status.Configuration, q.InitialConfiguration) || status.Status != 1 {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_STOP_UNCONFIRMED")
		}
		q.Pending, q.StopConfirmed = "", true
		if err = n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_stopped"); err != nil {
			return r, err
		}
	}
	if !q.RemoveConfirmed {
		q.Pending = "remove"
		if err := n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_remove_intent"); err != nil {
			return r, err
		}
		result, err := r.Component.Run(ctx, nil, "remove", r.ID, r.Configuration.Generation)
		if err != nil {
			return r, err
		}
		q.RemoveResult = &result
		status, err := r.Component.Run(ctx, nil, "status")
		if err != nil {
			return r, err
		}
		if status.InstalledConfiguration {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_REMOVE_UNCONFIRMED")
		}
		q.Pending, q.RemoveConfirmed, q.ManagerAbsent = "", true, true
		if err = n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_removed"); err != nil {
			return r, err
		}
	}
	// Re-read even when a prior close reached removal and then lost its bridge
	// completion. Retained historical absence never proves current absence.
	status, err := r.Component.Run(ctx, nil, "status")
	if err != nil {
		return r, err
	}
	if status.InstalledConfiguration {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_REMOVE_UNCONFIRMED")
	}
	producer, err := r.Component.ObserveControllerRetired(ctx)
	if err != nil {
		return r, err
	}
	if producer.HostBoot != q.ProducerBefore.HostBoot {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_RETIREMENT_HOST_CHANGED")
	}
	q.ProducerAfter = &producer
	if err = n.saveIOSSimulatorRetirement(ctx, &r, "network.ios_simulator_source_retirement_confirmed"); err != nil {
		return r, err
	}
	return r, nil
}
