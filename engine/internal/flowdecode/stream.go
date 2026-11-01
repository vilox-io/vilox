package flowdecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func streamAccess(p authz.Principal, workspace string) error {
	if workspace == "" || p.ID == "" || p.Revoked {
		return errors.New("FORBIDDEN")
	}
	return p.Require("view", workspace, false)
}
func (s *FlowStreamService) loadSession(ctx context.Context, workspace, principal, id string) (streamStored, error) {
	var value streamStored
	_, err := s.db.GetInWorkspace(ctx, "network_decode_stream", id, workspace, &value)
	if err == nil && (value.SessionID != id || value.WorkspaceID != workspace || value.PrincipalID != principal) {
		err = errors.New("NETWORK_STREAM_DECODER_OWNER_MISMATCH")
	}
	return value, err
}
func (s *FlowStreamService) context(ctx context.Context, workspace string, q StreamOpenRequest) ([]byte, string, func(), error) {
	if q.ContextID == "" {
		return nil, "", func() {}, nil
	}
	var config contracts.NetworkDecoderContext
	if _, err := s.db.GetInWorkspace(ctx, "network_decoder_context", q.ContextID, workspace, &config); err != nil {
		return nil, "", nil, err
	}
	if config.ContextID != q.ContextID || config.WorkspaceID != workspace || config.PluginID != q.PluginID || config.PluginVersion != q.PluginVersion || config.DecoderID != q.DecoderID {
		return nil, "", nil, errors.New("NETWORK_DECODER_CONTEXT_SCOPE_MISMATCH")
	}
	body, item, release, err := s.evidence.ReadOwned(ctx, config.EvidenceID, workspace)
	if err != nil {
		return nil, "", nil, err
	}
	if item.Kind != "network_decoder_context" || item.Truncated || item.Hash != config.Hash || digest.Hash(body) != config.Hash {
		release()
		return nil, "", nil, errors.New("NETWORK_DECODER_CONTEXT_HASH_MISMATCH")
	}
	return body, config.EvidenceID, release, nil
}

func (s *FlowStreamService) Open(ctx context.Context, workspace string, p authz.Principal, q StreamOpenRequest) (StreamSession, error) {
	if err := streamAccess(p, workspace); err != nil {
		return StreamSession{}, err
	}
	if q.FlowID == "" || q.PluginID == "" || q.PluginVersion == "" || q.DecoderID == "" {
		return StreamSession{}, errors.New("NETWORK_STREAM_DECODER_REQUEST_INVALID")
	}
	if err := s.db.DispatchError(); err != nil {
		return StreamSession{}, err
	}
	var flow contracts.Flow
	revision, err := s.db.GetInWorkspace(ctx, "flow", q.FlowID, workspace, &flow)
	if err != nil {
		return StreamSession{}, err
	}
	if flow.FlowID != q.FlowID || flow.BindingID == "" || flow.SessionID == "" {
		return StreamSession{}, errors.New("NETWORK_STREAM_DECODER_FLOW_MISMATCH")
	}
	// A published response checkpoint owns actual headers, including empty maps.
	// Starting sooner would freeze guessed compression/upgrade negotiation.
	if flow.Status == 0 {
		return StreamSession{}, errors.New("NETWORK_STREAM_DECODER_NOT_READY")
	}
	configuration, contextEvidence, releaseContext, err := s.context(ctx, workspace, q)
	if err != nil {
		return StreamSession{}, err
	}
	defer releaseContext()
	var plugin extensions.Installed
	if len(configuration) > 0 {
		plugin, err = s.plugins.ValidateDecoderContext(q.PluginID, q.PluginVersion, q.DecoderID, configuration)
	} else {
		var release func()
		plugin, release, err = s.plugins.Acquire(q.PluginID, q.PluginVersion)
		if err == nil {
			release()
		}
	}
	if err != nil {
		return StreamSession{}, err
	}
	declared := false
	for _, d := range plugin.Decoders {
		if d.ID == q.DecoderID && d.StreamCommand != "" {
			declared = true
		}
	}
	if !declared {
		return StreamSession{}, errors.New("PLUGIN_DECODER_STREAM_NOT_DECLARED")
	}
	s.mu.Lock()
	if s.closing || s.closedOwners[p.ID] {
		s.mu.Unlock()
		return StreamSession{}, errors.New("NETWORK_STREAM_DECODER_OWNER_CLOSED")
	}
	life, cancel := context.WithCancel(s.life)
	e := &streamEntry{sessionID: store.ID("decode_stream"), workspaceID: workspace, principalID: p.ID, life: life, cancel: cancel, done: make(chan struct{}), sources: map[string]contracts.EvidenceItem{}}
	e.data = streamStored{StreamSession: StreamSession{SessionID: e.sessionID, WorkspaceID: e.workspaceID, PrincipalID: e.principalID, StreamOpenRequest: q, ContextHash: digest.Hash(configuration), ContextEvidenceID: contextEvidence, State: "open", Status: "decoded", SourceSequence: "0", CreatedAt: store.Now()}, Flow: flow, SourceEvidenceIDs: []string{}}
	e.data.ResourceID = e.data.SessionID + ":network_decode_stream"
	s.entries[e.sessionID] = e
	s.mu.Unlock()
	stopOpen := context.AfterFunc(ctx, cancel)
	defer stopOpen()
	fail := func(cause error) (StreamSession, error) {
		s.finish(e, cause)
		return e.data.StreamSession, errors.Join(cause, e.closeErr)
	}
	if contextEvidence != "" {
		e.pins = append(e.pins, s.evidence.Lease(contextEvidence))
	}
	initBytes, err := json.Marshal(map[string]any{"flow": flow, "flowRevision": strconv.FormatInt(revision, 10), "workspaceId": workspace, "principalId": p.ID, "pluginId": q.PluginID, "pluginVersion": q.PluginVersion, "decoderId": q.DecoderID, "contextHash": e.data.ContextHash, "context": json.RawMessage(configuration)})
	if err != nil || len(initBytes) > contracts.RPCRequestBytes {
		return fail(errors.New("NETWORK_STREAM_DECODER_INIT_TOO_LARGE"))
	}
	_, pin, err := s.evidence.PutStagePinned(life, workspace, []evidence.StageWrite{{Kind: "network_decode_stream_init", Body: initBytes}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		e.data.InitEvidenceID = items[0].EvidenceID
		return []store.Doc{{Kind: "network_decode_stream", ID: e.data.SessionID, Workspace: workspace, Value: e.data, CreateOnly: true}, {Kind: "closure", ID: e.data.ResourceID, Workspace: workspace, Value: s.closure(e.data, "pending", ""), CreateOnly: true}}, []store.EventData{{Workspace: workspace, Kind: "network.decoder_stream_opened", Subject: e.data.SessionID}}, nil
	})
	if err != nil {
		e.data.InitEvidenceID = ""
		return fail(err)
	}
	e.pins = append(e.pins, pin)
	e.data.ProcessAttempted = true
	if err = s.save(life, e.data); err != nil {
		return fail(err)
	}
	decoder, init, err := s.plugins.OpenDecoderStream(life, q.PluginID, q.PluginVersion, q.DecoderID, flow, configuration, func(d *extensions.DecoderStream) error {
		e.decoder = d
		boot, err := providers.ReadHostRuntimeBoot()
		if err != nil {
			return err
		}
		process, exists, err := providers.ReadRuntimeProcess(d.ProcessID())
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("NETWORK_STREAM_DECODER_PROCESS_UNCONFIRMED")
		}
		e.data.ProcessOwner = &devicestream.HostOwner{HostBoot: boot, PID: process.PID, UID: process.UID, StartSeconds: process.Seconds, StartMicros: process.Microseconds, Executable: process.Executable}
		manifest, err := os.ReadFile(filepath.Join(d.Plugin.Directory, "vilox-plugin.json"))
		if err != nil {
			return err
		}
		e.data.ManifestHash = digest.Hash(manifest)
		return s.save(life, e.data)
	})
	if err != nil {
		return fail(err)
	}
	e.decoder = decoder
	if err = s.publish(life, e, init, nil); err != nil {
		return fail(err)
	}
	if e.terminalStored {
		s.finish(e, nil)
		return e.data.StreamSession, e.closeErr
	}
	result := e.data.StreamSession
	// The Open RPC's deadline only governs admission/init; the service now owns
	// the session. CloseOwned and Engine Close explicitly cancel that lifetime.
	stopOpen()
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	go s.run(e)
	return result, nil
}

func (s *FlowStreamService) closure(d streamStored, status, proof string) contracts.ResourceClosure {
	c := contracts.ResourceClosure{ResourceID: d.ResourceID, Kind: "network_decode_stream", OwnerScope: "manual", OwnerID: d.PrincipalID, DeviceID: d.Flow.DeviceID, Status: status, Critical: true, RequiredForVerdict: true, ProofRef: proof, Metadata: map[string]any{"sessionId": d.SessionID, "flowId": d.FlowID, "pluginId": d.PluginID, "pluginVersion": d.PluginVersion, "decoderId": d.DecoderID}}
	if status == "unresolved" {
		c.Reason = "decoder process group retirement unconfirmed"
	}
	return c
}
func (s *FlowStreamService) save(ctx context.Context, d streamStored) error {
	return s.db.Put(ctx, "network_decode_stream", d.SessionID, d.WorkspaceID, d)
}
func sameStreamFlow(a, b contracts.Flow) bool {
	return a.FlowID == b.FlowID && a.BindingID == b.BindingID && a.SessionID == b.SessionID && a.DeviceID == b.DeviceID && a.Generation == b.Generation && a.URL == b.URL && a.Method == b.Method
}
func (s *FlowStreamService) chunk(ctx context.Context, e *streamEntry, flow contracts.Flow, c contracts.NetworkStreamChunk) error {
	if !sameStreamFlow(e.data.Flow, flow) || c.FlowID != flow.FlowID || c.SessionID != flow.SessionID || c.BindingID != flow.BindingID || c.DeviceID != flow.DeviceID {
		return errors.New("NETWORK_STREAM_DECODER_SOURCE_MISMATCH")
	}
	belongs := false
	for _, ref := range flow.StreamEvidenceRefs {
		if ref == c.EvidenceID {
			belongs = true
			break
		}
	}
	if !belongs {
		return errors.New("NETWORK_STREAM_DECODER_FOREIGN_EVIDENCE")
	}
	body, item, release, err := s.evidence.ReadOwned(ctx, c.EvidenceID, e.data.WorkspaceID)
	if err != nil {
		return err
	}
	defer release()
	kind := "network_stream_body"
	if c.Kind == "websocket" {
		kind = "websocket_frames"
	}
	if item.Truncated || item.Kind != kind || item.Hash != c.Hash || digest.Hash(body) != c.Hash || item.Size != c.Size || strconv.Itoa(len(body)) != c.Size || item.FlowID != "" && item.FlowID != flow.FlowID || item.BindingID != "" && item.BindingID != flow.BindingID {
		return errors.New("NETWORK_STREAM_DECODER_EVIDENCE_MISMATCH")
	}
	e.pins = append(e.pins, s.evidence.Lease(item.EvidenceID))
	e.data.PendingSource = &c
	if err = s.save(ctx, e.data); err != nil {
		return err
	}
	reply, err := e.decoder.Chunk(ctx, extensions.DecoderStreamChunk{FlowID: c.FlowID, Sequence: c.Sequence, Kind: c.Kind, Direction: c.Direction, Offset: c.Offset, EvidenceID: c.EvidenceID, Hash: c.Hash, Body: body})
	if err != nil {
		return err
	}
	e.sources[item.EvidenceID] = item
	e.data.SourceSequence = c.Sequence
	e.data.SourceEvidenceIDs = append(e.data.SourceEvidenceIDs, item.EvidenceID)
	e.data.PendingSource = nil
	return s.publish(ctx, e, reply, nil)
}
func (s *FlowStreamService) run(e *streamEntry) {
	var cause error
	defer func() { s.finish(e, cause) }()
	for {
		wake := s.db.Wake()
		state, err := s.net.StreamState(e.life, e.data.WorkspaceID, e.data.FlowID, e.data.SourceCursor, 100)
		if err != nil {
			cause = err
			return
		}
		if !sameStreamFlow(e.data.Flow, state.Flow) {
			cause = errors.New("NETWORK_STREAM_DECODER_SOURCE_MISMATCH")
			return
		}
		for _, c := range state.Chunks {
			if err = s.chunk(e.life, e, state.Flow, c); err != nil {
				cause = err
				return
			}
			if e.terminalStored {
				return
			}
		}
		if e.data.SourceCursor != state.NextCursor {
			e.data.SourceCursor = state.NextCursor
			if err = s.save(e.life, e.data); err != nil {
				cause = err
				return
			}
		}
		if state.Drained && state.Flow.Lifecycle != "open" {
			reply, err := e.decoder.End(e.life, state.Complete)
			if err != nil {
				cause = err
				return
			}
			if err = s.publish(e.life, e, reply, nil); err != nil {
				cause = err
			}
			return
		}
		if !state.Drained {
			continue
		}
		select {
		case <-e.decoder.Done():
			cause = e.life.Err()
			if cause == nil {
				cause = e.decoder.Err()
			}
			return
		case <-e.life.Done():
			cause = e.life.Err()
			return
		case <-s.db.DurabilityDone():
			cause = s.db.DispatchError()
			return
		case <-wake:
		}
	}
}
