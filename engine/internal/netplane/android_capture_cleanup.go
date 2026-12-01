package netplane

import (
	"context"
	"errors"
)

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
	n.mu.Unlock()
	if err != nil {
		return err
	}
	return s.closeCapture(ctx, r)
}
