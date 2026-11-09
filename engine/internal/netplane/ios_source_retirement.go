package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// A human network.close may retire an uncertain original source independently.
// The original Pending/configure remains in the record, with unknown outcome.
// These stop/remove intents have their own history and platform observations.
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
}

func iosSimulatorSourceRetired(r iosSimulatorCaptureRecord) bool {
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
		result, err := r.Component.Run(ctx, nil, "stop", r.ID, r.Configuration.Generation)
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
