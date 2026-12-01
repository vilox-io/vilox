package netplane

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
)

// RecoverReadOnly closes every native Android capture left by a previous
// Engine process. A capture is live state; it is never resumed.
func (s *AndroidCaptureService) RecoverReadOnly(ctx context.Context) ([]contracts.AndroidNetworkCapture, error) {
	rows, err := s.n.DB.List(ctx, "android_capture", "")
	if err != nil {
		return nil, err
	}
	out := []contracts.AndroidNetworkCapture{}
	for _, raw := range rows {
		var r androidCaptureRecord
		if err := contracts.DecodeJSON(raw, &r); err != nil {
			return out, err
		}
		if err := s.closeCapture(ctx, r); err != nil {
			slog.Warn("android capture left by previous run", "captureId", r.Capture.CaptureID, "error", err)
		}
		out = append(out, r.Capture)
	}
	return out, nil
}

func (n *Netplane) closeAndroidCapture(ctx context.Context, workspace, sessionID string, shutdown bool) error {
	n.mu.Lock()
	var session Session
	_, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil || session.Capture.Facts.Platform != "android" || session.Capture.Facts.NativeCaptureID == "" {
		n.mu.Unlock()
		return err
	}
	if !shutdown && session.Owner.RunID != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	if n.AndroidCapture == nil {
		n.mu.Unlock()
		return errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	s := n.AndroidCapture
	r, _, err := s.record(ctx, workspace, session.Capture.Facts.NativeCaptureID)
	if err == nil && (r.Capture.SessionID != sessionID || r.Capture.Owner.DeviceID != session.DeviceID) {
		err = errors.New("ANDROID_CAPTURE_SESSION_OWNER_CHANGED")
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	return s.closeCapture(ctx, r)
}
