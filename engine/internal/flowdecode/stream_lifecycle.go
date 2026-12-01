package flowdecode

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

func (s *FlowStreamService) diagnostic(e *streamEntry, cause error) error {
	code := "NETWORK_STREAM_DECODER_FAILED"
	if errors.Is(cause, context.Canceled) {
		code = "NETWORK_STREAM_DECODER_CANCELED"
	}
	failure := &contracts.FlowDecodeError{Code: code, Message: cause.Error()}
	e.data.Error = failure
	reply := extensions.DecoderStreamResponse{Type: "diagnostic", FlowID: e.data.FlowID, Sequence: e.data.SourceSequence, Pending: e.data.Pending, Terminal: true, SourceEvidenceIDs: append([]string{}, e.data.SourceEvidenceIDs...), Output: map[string]any{"schemaVersion": 1, "flowId": e.data.FlowID, "status": "partial", "sections": []any{}}}
	return s.publish(context.Background(), e, reply, failure)
}
func (s *FlowStreamService) finish(e *streamEntry, cause error) {
	defer func() { s.mu.Lock(); delete(s.entries, e.sessionID); s.mu.Unlock(); close(e.done) }()
	defer func() {
		for _, release := range e.pins {
			release()
		}
	}()
	e.cancel()
	var closeErr, publicationErr error
	proof := "decoder-not-started:" + e.data.SessionID
	if e.decoder != nil {
		closeErr = e.decoder.Close()
		proof = "decoder-process-group-reaped:" + e.data.SessionID
	}
	if e.data.InitEvidenceID == "" {
		e.closeErr = closeErr
		return
	}
	if !e.terminalStored {
		if cause == nil {
			cause = errors.New("NETWORK_STREAM_DECODER_CLOSED")
		}
		e.data.Status, e.data.Complete = "partial", false
		publicationErr = s.diagnostic(e, cause)
		if publicationErr != nil {
			e.data.Error = &contracts.FlowDecodeError{Code: "NETWORK_STREAM_DECODER_PUBLICATION_FAILED", Message: publicationErr.Error()}
		}
	}
	e.data.State, e.data.ClosedAt = "closed", store.Now()
	if closeErr != nil {
		e.data.State, e.data.ClosedAt = "unresolved", ""
		proof = ""
	}
	e.closeErr = errors.Join(closeErr, publicationErr, s.db.Batch(context.Background(), []store.Doc{{Kind: "network_decode_stream", ID: e.data.SessionID, Workspace: e.data.WorkspaceID, Value: e.data}, {Kind: "closure", ID: e.data.ResourceID, Workspace: e.data.WorkspaceID, Value: s.closure(e.data, e.data.State, proof)}}, "network.decoder_stream_closed", e.data.SessionID, nil))
}
func (s *FlowStreamService) CloseSession(ctx context.Context, workspace string, p authz.Principal, id string) error {
	if err := streamAccess(p, workspace); err != nil {
		return err
	}
	if _, err := s.loadSession(ctx, workspace, p.ID, id); err != nil {
		return err
	}
	s.mu.Lock()
	e := s.entries[id]
	if e != nil && (e.workspaceID != workspace || e.principalID != p.ID) {
		s.mu.Unlock()
		return errors.New("NETWORK_STREAM_DECODER_OWNER_MISMATCH")
	}
	if e != nil {
		e.cancel()
	}
	s.mu.Unlock()
	if e == nil {
		d, err := s.loadSession(ctx, workspace, p.ID, id)
		if err != nil {
			return err
		}
		if d.State == "closed" {
			return nil
		}
		return errors.New("NETWORK_STREAM_DECODER_RECOVERY_REQUIRED")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-e.done:
		return e.closeErr
	}
}

// CloseOwned seals all future admissions for this principal before cancelling
// its sessions. Each producer settles independently, outside the service lock.
func (s *FlowStreamService) CloseOwned(ctx context.Context, principalID string) error {
	s.mu.Lock()
	s.closedOwners[principalID] = true
	entries := []*streamEntry{}
	for _, e := range s.entries {
		if e.principalID == principalID {
			e.cancel()
			entries = append(entries, e)
		}
	}
	s.mu.Unlock()
	return waitStreamEntries(ctx, entries)
}
func (s *FlowStreamService) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closing = true
	s.cancel()
	entries := []*streamEntry{}
	for _, e := range s.entries {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	// All admitted opens already have an entry before releasing the same lock.
	return waitStreamEntries(ctx, entries)
}
func waitStreamEntries(ctx context.Context, entries []*streamEntry) error {
	var result error
	for _, e := range entries {
		select {
		case <-ctx.Done():
			return errors.Join(result, ctx.Err())
		case <-e.done:
			result = errors.Join(result, e.closeErr)
		}
	}
	return result
}
