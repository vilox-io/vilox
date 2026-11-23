package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// The original listener cannot be resurrected. This proves only withdrawal of
// this Session's transient Harmony VPN/host resources, not OS-global VPN state.
// Caller rechecks listener absence under n.mu and commits these revision guards.
func (n *Netplane) retiredHarmonyResumeFacts(ctx context.Context, s Session) (contracts.NetworkSessionCapture, []store.Doc, error) {
	fail := func(err error) (contracts.NetworkSessionCapture, []store.Doc, error) { return s.Capture, nil, err }
	if (s.State != "unresolved" && s.State != "paused") || s.Owner.Kind != "run" || s.Owner.RunID == "" || s.Handover.RunOwner != s.Owner || s.Handover.ManualOwner.Kind != "manual" || s.Handover.ManualOwner.PrincipalID == "" || s.Handover.SnapshotID == "" || s.Capture.Facts.Platform != "harmony" || s.Capture.Facts.SourceTermination == nil || n.HarmonyCapture == nil {
		return fail(errors.New("NETWORK_SESSION_OWNER_CHANGED"))
	}
	var snapshot Snapshot
	revision, err := n.DB.GetInWorkspace(ctx, "manual_network_snapshot", s.Handover.SnapshotID, s.WorkspaceID, &snapshot)
	if err != nil {
		return fail(err)
	}
	if snapshot.SnapshotID != s.Handover.SnapshotID || snapshot.WorkspaceID != s.WorkspaceID || snapshot.SessionID != s.SessionID || snapshot.DeviceID != s.DeviceID || snapshot.BindingID != s.BindingID || snapshot.Generation != s.Generation || snapshot.RuleRevision != s.RuleRevision || snapshot.BorrowedBy != s.Owner.RunID || snapshot.Reason != "borrow" || snapshot.State != "sealed" || snapshot.InFlight != 0 {
		return fail(errors.New("NETWORK_SESSION_BINDING_RETIREMENT_UNCONFIRMED"))
	}
	r, sourceRevision, err := n.HarmonyCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return fail(err)
	}
	if r.RunID != s.Owner.RunID || r.AttemptID == "" || r.Plan.Owner.NetworkSessionID != s.SessionID || r.Device.DeviceID != s.DeviceID || !sourceRetirementComplete(r) || captureHash(s.Capture.Facts.SourceTermination) != captureHash(r.SourceRetirement.Proof) {
		return fail(errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED"))
	}
	if err := n.harmonyClosedRunSourceProof(ctx, r); err != nil {
		return fail(err)
	}
	docs, err := n.captureProofLocked(ctx, s)
	if err != nil {
		return fail(err)
	}
	// captureProofLocked returns the exact capture and VPN closure guards. Join
	// the full retirement validation above to that same capture revision.
	for _, doc := range docs {
		if doc.Kind == "harmony_capture" && doc.ID == r.Plan.Owner.CaptureID && (doc.Expected == nil || *doc.Expected != sourceRevision) {
			return fail(store.ErrConflict)
		}
	}
	docs = append(docs, store.Doc{Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true})
	// Borrow suspended the manual capture and checked its closed ownership
	// before sealing this snapshot. Preserve those independent Session receipts;
	// the later attempt's NativeCaptureID does not replace their obligations.
	if len(s.Capture.Facts.ResourceIDs) == 0 {
		return fail(errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED"))
	}
	for _, id := range s.Capture.Facts.ResourceIDs {
		var resource contracts.ResourceClosure
		rr, err := n.DB.GetInWorkspace(ctx, "closure", id, s.WorkspaceID, &resource)
		if err != nil {
			return fail(err)
		}
		if resource.ResourceID != id || resource.DeviceID != s.DeviceID || resource.OwnerScope != "network_session" || resource.OwnerID != s.SessionID || resource.Status != "closed" || resource.ProofRef == "" || resource.Metadata["bindingId"] != snapshot.BindingID || resource.Kind != "harmony_vpn_capture" && resource.Kind != "vpn_packet_carrier" {
			return fail(errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED"))
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: s.WorkspaceID, Expected: &rr, ReadOnly: true})
	}
	capture, err := n.captureClosureFacts(ctx, s)
	if err != nil {
		return fail(err)
	}
	// Harmony never saved a persistent system configuration lease. The complete
	// native retirement and joined host receipts withdraw only its owned VPN.
	capture.Facts.ErrorCode = ""
	capture.Facts.TrafficVerified = false
	return capture, docs, nil
}
