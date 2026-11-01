package flowdecode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"sync"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

type streamArtifact struct {
	SessionID      string                   `json:"sessionId"`
	WorkspaceID    string                   `json:"workspaceId"`
	PrincipalID    string                   `json:"principalId"`
	PluginID       string                   `json:"pluginId"`
	PluginVersion  string                   `json:"pluginVersion"`
	DecoderID      string                   `json:"decoderId"`
	ManifestHash   string                   `json:"manifestHash"`
	ContextHash    string                   `json:"contextHash"`
	InitEvidenceID string                   `json:"initEvidenceId"`
	SourceEvidence []contracts.EvidenceItem `json:"sourceEvidence"`
	Record         StreamRecord             `json:"record"`
}
type streamRecordIndex struct {
	SessionID  string `json:"sessionId"`
	Sequence   int64  `json:"sequence"`
	EvidenceID string `json:"evidenceId"`
}

func streamRecordID(id string, seq int64) string { return id + ":" + strconv.FormatInt(seq, 10) }

func (s *FlowStreamService) publish(ctx context.Context, e *streamEntry, reply extensions.DecoderStreamResponse, hostError *contracts.FlowDecodeError) error {
	raw, err := json.Marshal(reply.Output)
	if err != nil {
		return err
	}
	var output contracts.FlowDecodeOutput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&output); err != nil {
		return err
	}
	if err = contracts.Validate("FlowDecodeOutput", output); err != nil {
		return errors.New("PLUGIN_DECODER_OUTPUT_INVALID")
	}
	if output.FlowID != e.data.FlowID {
		return errors.New("PLUGIN_DECODER_FLOW_ID_MISMATCH")
	}
	if reply.Terminal && reply.Type != "end" && output.Status == "decoded" && hostError == nil {
		hostError = &contracts.FlowDecodeError{Code: "NETWORK_STREAM_DECODER_EARLY_END", Message: "The decoder ended before source coverage was proven complete."}
		output.Status = "partial"
		e.data.Error = hostError
	}
	record := StreamRecord{Sequence: strconv.FormatInt(e.data.OutputCount+1, 10), Type: reply.Type, SourceSequence: reply.Sequence, SourceEvidenceIDs: reply.SourceEvidenceIDs, Pending: reply.Pending, Terminal: reply.Terminal, Complete: reply.Complete, Output: output, Error: hostError}
	artifact := streamArtifact{SessionID: e.data.SessionID, WorkspaceID: e.data.WorkspaceID, PrincipalID: e.data.PrincipalID, PluginID: e.data.PluginID, PluginVersion: e.data.PluginVersion, DecoderID: e.data.DecoderID, ManifestHash: e.data.ManifestHash, ContextHash: e.data.ContextHash, InitEvidenceID: e.data.InitEvidenceID, SourceEvidence: []contracts.EvidenceItem{}, Record: record}
	for _, id := range reply.SourceEvidenceIDs {
		item, ok := e.sources[id]
		if !ok {
			if _, err = s.db.GetInWorkspace(ctx, "evidence", id, e.data.WorkspaceID, &item); err != nil {
				return err
			}
		}
		artifact.SourceEvidence = append(artifact.SourceEvidence, item)
	}
	body, err := json.Marshal(artifact)
	if err != nil || len(body)+4096 > contracts.RPCResponseBytes {
		return errors.New("NETWORK_STREAM_DECODER_OUTPUT_TOO_LARGE")
	}
	next := e.data
	next.OutputCount++
	next.Pending, next.Complete = reply.Pending, reply.Complete
	if output.Status != "decoded" || hostError != nil {
		next.Status = "partial"
	}
	_, pin, err := s.evidence.PutStagePinned(ctx, e.data.WorkspaceID, []evidence.StageWrite{{Kind: "network_decode_stream_output", Body: body}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		index := streamRecordIndex{SessionID: next.SessionID, Sequence: next.OutputCount, EvidenceID: items[0].EvidenceID}
		return []store.Doc{{Kind: "network_decode_stream_output", ID: streamRecordID(next.SessionID, next.OutputCount), Workspace: next.WorkspaceID, Value: index, CreateOnly: true}, {Kind: "network_decode_stream", ID: next.SessionID, Workspace: next.WorkspaceID, Value: next}}, []store.EventData{{Workspace: next.WorkspaceID, Kind: "network.decoder_stream_output", Subject: next.SessionID, Data: map[string]any{"sequence": record.Sequence, "evidenceId": index.EvidenceID}}}, nil
	})
	if err != nil {
		return err
	}
	e.data = next
	e.terminalStored = reply.Terminal
	e.pins = append(e.pins, pin)
	return nil
}

type streamReadCursor struct {
	Workspace string `json:"workspace"`
	Principal string `json:"principal"`
	Session   string `json:"session"`
	After     int64  `json:"after"`
	High      int64  `json:"high"`
}

func encodeStreamCursor(c streamReadCursor) string {
	body, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(body)
}
func parseStreamCursor(raw, workspace, principal, session string) (streamReadCursor, error) {
	c := streamReadCursor{Workspace: workspace, Principal: principal, Session: session}
	if raw == "" {
		return c, nil
	}
	if len(raw) > 4096 {
		return c, errors.New("NETWORK_STREAM_DECODER_CURSOR_INVALID")
	}
	body, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || contracts.DecodeJSON(body, &c) != nil || c.Workspace != workspace || c.Principal != principal || c.Session != session || c.After < 0 || c.High < 0 || c.High != 0 && c.High < c.After {
		return c, errors.New("NETWORK_STREAM_DECODER_CURSOR_INVALID")
	}
	return c, nil
}
func (s *FlowStreamService) Read(ctx context.Context, workspace string, p authz.Principal, q StreamReadRequest) (page StreamPage, release func(), err error) {
	page = StreamPage{Records: []StreamRecord{}}
	pins := []func(){}
	release = sync.OnceFunc(func() {
		for _, pin := range pins {
			pin()
		}
	})
	defer func() {
		if err != nil {
			release()
		}
	}()
	if err := streamAccess(p, workspace); err != nil {
		return page, release, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 100 {
		return page, release, errors.New("NETWORK_STREAM_DECODER_PAGE_INVALID")
	}
	cursor, err := parseStreamCursor(q.Cursor, workspace, p.ID, q.SessionID)
	if err != nil {
		return page, release, err
	}
	for {
		wake := s.db.Wake()
		d, err := s.loadSession(ctx, workspace, p.ID, q.SessionID)
		if err != nil {
			return page, release, err
		}
		if cursor.After > d.OutputCount || cursor.High > d.OutputCount {
			return page, release, errors.New("NETWORK_STREAM_DECODER_CURSOR_AHEAD")
		}
		high := cursor.High
		if high == 0 {
			high = d.OutputCount
		}
		if q.Wait && cursor.High == 0 && high == cursor.After && d.State == "open" {
			select {
			case <-ctx.Done():
				return page, release, ctx.Err()
			case <-s.db.DurabilityDone():
				return page, release, s.db.DispatchError()
			case <-wake:
				continue
			}
		}
		page.Session = d.StreamSession
		page.HighWatermark = strconv.FormatInt(high, 10)
		after := cursor.After
		used := 4096
		for seq := after + 1; seq <= high && len(page.Records) < limit; seq++ {
			record, pin, err := s.readRecord(ctx, d, seq)
			if err != nil {
				if err.Error() == "EVIDENCE_READ_MEMORY_BUDGET" && len(page.Records) > 0 {
					break
				}
				return page, release, err
			}
			pins = append(pins, pin)
			raw, err := json.Marshal(record)
			if err != nil {
				return page, release, err
			}
			if used+len(raw)+1 > contracts.RPCResponseBytes {
				if len(page.Records) == 0 {
					return page, release, errors.New("NETWORK_STREAM_DECODER_OUTPUT_TOO_LARGE")
				}
				break
			}
			used += len(raw) + 1
			page.Records = append(page.Records, record)
			after = seq
		}
		if after < high {
			next := cursor
			next.After, next.High = after, high
			page.NextCursor = encodeStreamCursor(next)
		}
		resume := cursor
		resume.After, resume.High = after, 0
		page.ResumeCursor = encodeStreamCursor(resume)
		encoded, err := json.Marshal(contracts.APIResponse{Result: page, AsOf: strconv.FormatInt(1<<63-1, 10)})
		if err != nil || len(encoded) > contracts.RPCResponseBytes {
			return page, release, errors.New("NETWORK_STREAM_DECODER_OUTPUT_TOO_LARGE")
		}
		return page, release, nil
	}
}
func (s *FlowStreamService) readRecord(ctx context.Context, d streamStored, seq int64) (StreamRecord, func(), error) {
	var index streamRecordIndex
	if _, err := s.db.GetInWorkspace(ctx, "network_decode_stream_output", streamRecordID(d.SessionID, seq), d.WorkspaceID, &index); err != nil {
		return StreamRecord{}, nil, err
	}
	if index.SessionID != d.SessionID || index.Sequence != seq {
		return StreamRecord{}, nil, errors.New("NETWORK_STREAM_DECODER_OUTPUT_IDENTITY_MISMATCH")
	}
	body, item, release, err := s.evidence.ReadOwned(ctx, index.EvidenceID, d.WorkspaceID)
	if err != nil {
		return StreamRecord{}, nil, err
	}
	owned := false
	defer func() {
		if !owned {
			release()
		}
	}()
	if item.Kind != "network_decode_stream_output" || item.Truncated {
		return StreamRecord{}, nil, errors.New("NETWORK_STREAM_DECODER_OUTPUT_IDENTITY_MISMATCH")
	}
	var artifact streamArtifact
	if err = contracts.DecodeJSON(body, &artifact); err != nil {
		return StreamRecord{}, nil, err
	}
	if artifact.SessionID != d.SessionID || artifact.WorkspaceID != d.WorkspaceID || artifact.PrincipalID != d.PrincipalID || artifact.PluginID != d.PluginID || artifact.PluginVersion != d.PluginVersion || artifact.DecoderID != d.DecoderID || artifact.ManifestHash != d.ManifestHash || artifact.ContextHash != d.ContextHash || artifact.InitEvidenceID != d.InitEvidenceID || artifact.Record.Sequence != strconv.FormatInt(seq, 10) || artifact.Record.Output.FlowID != d.FlowID {
		return StreamRecord{}, nil, errors.New("NETWORK_STREAM_DECODER_OUTPUT_IDENTITY_MISMATCH")
	}
	artifact.Record.EvidenceID = index.EvidenceID
	owned = true
	return artifact.Record, release, nil
}
