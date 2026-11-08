package netplane

import (
	"context"
	"errors"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Harmony cannot query retained system VPN trust. Product approval admits the
// one public Extension entry; App input still waits for this plan's real TUN,
// App policy and authenticated host carrier. Unknown never becomes granted.
func capturePermissionAdmissible(c contracts.NetworkSessionCapture) bool {
	if c.Facts.ProxyAttachmentID != "" {
		return c.Facts.Permission == "granted"
	}
	return c.Facts.Permission == "granted" || c.Facts.Platform == "harmony" && c.Facts.Permission == "unknown"
}

func (n *Netplane) verifyHarmonySessionCapture(ctx context.Context, p authz.Principal, s Session) (Session, error) {
	if n.HarmonyCapture == nil || s.Capture.Facts.NativeCaptureID == "" {
		return s, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
	}
	service := n.HarmonyCapture
	c := s.Capture
	id := c.Facts.NativeCaptureID
	r, _, err := service.record(ctx, s.WorkspaceID, id)
	if err == nil {
		r, err = service.status(ctx, r)
	}
	if err != nil {
		return s, err
	}
	_, routing, err := service.routing(ctx, s)
	if err != nil {
		return s, err
	}
	c.Facts.Permission = routing.Permission
	c.Facts.CarrierID = r.CarrierID
	c.Facts.AdmissionProof, c.Facts.SystemConsent = r.Result.AdmissionProof, r.Result.SystemConsent
	c.Facts.ResourceIDs = []string{harmonyCaptureResource(r).ResourceID}
	if r.CarrierID != "" {
		c.Facts.ResourceIDs = append(c.Facts.ResourceIDs, id+":carrier")
	}
	c.Facts.EvidenceRefs = []string{"native-capture-plan:" + id + ":" + r.Plan.PlanHash}
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	c.Facts.ErrorCode = r.ErrorCode
	c.State = "authorization_required"
	if !r.Closed {
		c.Facts.Permission = r.Result.Permission
	}
	approved := c.Grant.ScopeHash == c.ScopeHash && c.ScopeHash != "" && captureHash(c.Grant.Scope) == c.ScopeHash
	if approved && !r.Pending && r.ErrorCode == "" {
		if c.Scope.Authority.Kind == "definition" {
			if err = service.Close(ctx, s.WorkspaceID, id); err != nil {
				return s, err
			}
			r, _, err = service.record(ctx, s.WorkspaceID, id)
			if err != nil {
				return s, err
			}
			c.State = "ready"
			c.Facts.Permission = routing.Permission
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
			c.Facts.AdmissionProof, c.Facts.SystemConsent = r.Result.AdmissionProof, r.Result.SystemConsent
		} else if !r.Closed {
			if r.Result.Permission == "granted" && r.Result.State != "active" {
				r, _, err = service.record(ctx, s.WorkspaceID, id)
				if err == nil {
					r, err = service.mutate(ctx, r, "start", store.ID("capture_start"))
				}
				if err != nil {
					return s, err
				}
			}
			if r.Result.State == "active" {
				if err = service.running(ctx, r); err != nil {
					return s, err
				}
				c.State = "active"
				c.Facts.SourceStrength = "connection"
				c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "apps", AppIDs: slices.Clone(r.Plan.AppIDs)}
			}
		}
	}
	if r.Pending {
		c.State = "preparing"
	}
	return n.saveSessionCapture(ctx, s, c, "network.capture_verified")
}

func (n *Netplane) restoreManualHarmonyCapture(ctx context.Context, s Session, manual contracts.NetworkSessionCapture, owner contracts.NetworkSessionOwner) (Session, error) {
	if n.HarmonyCapture == nil {
		return s, errors.New("HARMONY_CAPTURE_UNAVAILABLE")
	}
	if manual.Grant.ScopeHash != manual.ScopeHash || captureHash(manual.Scope) != manual.ScopeHash || manual.Grant.ApprovedBy != owner.PrincipalID {
		return s, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	if manual.Scope.WorkspaceID != s.WorkspaceID || manual.Scope.SessionID != s.SessionID || manual.Scope.DeviceID != s.DeviceID || manual.Scope.DeviceIdentity != s.Capture.Scope.DeviceIdentity || manual.Scope.BootIdentity != s.Capture.Scope.BootIdentity || manual.Scope.ConnectionGeneration != s.Capture.Scope.ConnectionGeneration {
		return s, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	var p authz.Principal
	if _, err := n.DB.Get(ctx, "principal", owner.PrincipalID, &p); err != nil {
		return s, err
	}
	if err := p.Require("network.manual", s.WorkspaceID, false); err != nil {
		return s, err
	}
	var b contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", s.BindingID, s.WorkspaceID, &b); err != nil {
		return s, err
	}
	r, err := n.HarmonyCapture.Prepare(ctx, s, b, manual.Scope.Requested.AppIDs)
	if err != nil {
		return s, err
	}
	if r.Pending {
		return s, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Result.Permission != "granted" {
		r, err = n.HarmonyCapture.mutate(ctx, r, "consent", store.ID("capture_consent"))
		if err != nil {
			return s, err
		}
	}
	r, err = n.HarmonyCapture.awaitConsent(ctx, r)
	if err != nil {
		return s, err
	}
	if r.Pending || r.Result.Permission != "granted" {
		return s, errors.New("HARMONY_CAPTURE_PERMISSION_UNCONFIRMED")
	}
	r, err = n.HarmonyCapture.mutate(ctx, r, "start", store.ID("capture_start"))
	if err != nil {
		return s, err
	}
	if err = n.HarmonyCapture.running(ctx, r); err != nil {
		return s, err
	}
	return captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
}
