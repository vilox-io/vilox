package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// Observe device trust during explicit verification, before the Run can
// borrow the Session. No probe emits App traffic or changes trust settings.
func (n *Netplane) verifyCaptureTrust(ctx context.Context, s Session) (Session, error) {
	c := s.Capture
	if c.Scope.Authority.Kind != "definition" || c.State != "ready" ||
		c.ScopeHash == "" || c.Grant.ScopeHash != c.ScopeHash || NetworkTestCA(s).State == "not_required" {
		return s, nil
	}
	var trusted bool
	var err error
	var guards []store.Doc
	if c.Facts.Platform == "harmony" {
		var device contracts.Device
		if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return s, err
		}
		var material contracts.NetworkCaptureMaterials
		material, err = n.captureMaterials(ctx, s)
		if err == nil {
			observed, readErr := n.harmonyCertificateFacts(ctx, s, material)
			if errors.Is(readErr, store.ErrNotFound) && harmonyCaptureRequiresCA(s, device) {
				// A Session prepared before its CA dispatch existed, or whose
				// dispatch reply was lost, still owns this material. Sending it
				// again is idempotent, and the Agent's journal is the only
				// authority for the resulting trust.
				if readErr = n.prepareHarmonyCertificate(ctx, s); readErr == nil {
					observed, readErr = n.harmonyCertificateFacts(ctx, s, material)
				}
			}
			err = readErr
			if readErr == nil {
				trust := observed.Record.Trust
				trusted = trust.State == "enabled" && slices.ContainsFunc(trust.Matches, func(match contracts.HarmonyCertificateTrustMatch) bool {
					return match.Enabled
				})
			}
		}
	} else {
		var device contracts.Device
		if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return s, err
		}
		if device.Presence.Status != "present" || device.Control.Status != "connected" ||
			device.Platform != c.Facts.Platform || !NetworkTestDeviceScopeMatches(s, device) {
			return s, errors.New("NETWORK_CAPTURE_TRUST_BINDING_CHANGED")
		}
		guards = append(guards, store.DeviceBindingGuard(device))
		if n.ReadCaptureTrust == nil {
			return s, errors.New("NETWORK_CAPTURE_TRUST_OBSERVER_UNAVAILABLE")
		}
		ca, caErr := ReadHostCA(n.DB)
		if caErr != nil {
			return s, caErr
		}
		leaf, leafErr := ca.Leaf("capture-trust.vilox.invalid")
		if leafErr != nil {
			return s, leafErr
		}
		trusted, err = n.ReadCaptureTrust(ctx, device, contracts.NativeCaptureTrustRequest{
			CaSha256: digest.Hash(ca.Cert.Raw),
			CaDer:    base64.StdEncoding.EncodeToString(ca.Cert.Raw),
			LeafDer:  base64.StdEncoding.EncodeToString(leaf.Certificate[0]),
		})
	}
	if c.Facts.TrustVerified != trusted {
		next := s
		next.Capture.Facts.TrustVerified = trusted
		next.Capture.UpdatedAt = store.Now()
		saved, saveErr := n.saveCaptureTransition(ctx, s, next, "network.capture_ca_observed", guards...)
		return saved, errors.Join(err, saveErr)
	}
	return s, err
}
