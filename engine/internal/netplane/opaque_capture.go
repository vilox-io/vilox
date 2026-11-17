package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

// Opaque transport is not an HTTP request. Keep its byte-stream identity,
// explicit protocol layer and evidence in the original binding.
type opaqueCapture struct {
	t        *transparentIngress
	identity store.NetworkTransportIdentity
	initial  *store.NetworkTransportEvidenceRecord
}

type opaqueChunkMetadata struct {
	store.NetworkTransportIdentity
	Version                int                                  `json:"version"`
	OriginalDestination    string                               `json:"originalDestination,omitempty"`
	ApplicationEndpoint    string                               `json:"applicationEndpoint,omitempty"`
	StreamLayer            string                               `json:"streamLayer"`
	TLSApplication         *opaqueTLSLayer                      `json:"tlsApplication,omitempty"`
	Direction              string                               `json:"direction"`
	Sequence               int64                                `json:"sequence"`
	Offset                 int64                                `json:"offset"`
	Size                   int64                                `json:"size"`
	PayloadHash            string                               `json:"payloadHash"`
	PreviousHash           string                               `json:"previousHash,omitempty"`
	At                     string                               `json:"at"`
	RequestDomainExclusion *store.NetworkRequestDomainExclusion `json:"requestDomainExclusion,omitempty"`
}

type opaqueDirectionFacts struct {
	Direction                 string `json:"direction"`
	ReadBytes                 int64  `json:"readBytes"`
	CommittedBytes            int64  `json:"committedBytes"`
	RelayedBytes              int64  `json:"relayedBytes"`
	ChunkCount                int64  `json:"chunkCount"`
	LastMetadataHash          string `json:"lastMetadataHash,omitempty"`
	ReadEOF                   bool   `json:"readEOF"`
	ReadError                 string `json:"readError,omitempty"`
	CopyError                 string `json:"copyError,omitempty"`
	CaptureError              string `json:"captureError,omitempty"`
	AllObservedBytesPersisted bool   `json:"allObservedBytesPersisted"`
}

type opaqueCaptureReader struct {
	reader  io.Reader
	capture *opaqueCapture
	body    captureBuffer
	facts   opaqueDirectionFacts
}

func newOpaqueCapture(t *transparentIngress) *opaqueCapture {
	b := t.c.binding
	return &opaqueCapture{t: t, identity: store.NetworkTransportIdentity{
		WorkspaceID: t.l.workspaceID, SessionID: b.Info.SessionID, BindingID: b.Info.BindingID,
		DeviceID: b.Info.DeviceID, Generation: b.Info.Revision, OwnerScope: b.Info.OwnerScope,
		OwnerID: b.Info.OwnerID, AttemptID: b.Info.AttemptID, TunnelID: t.id, NativeConnectionID: t.nativeConnectionID,
	}}
}

func (c *opaqueCapture) reader(direction string, source io.Reader) *opaqueCaptureReader {
	return &opaqueCaptureReader{reader: source, capture: c,
		body:  captureBuffer{pool: c.t.n.captureMemory, workspace: c.identity.WorkspaceID},
		facts: opaqueDirectionFacts{Direction: direction}}
}

// Each direction owns one fixed-size buffer and waits for its real durable
// publication before reusing it. There is no growing queue or total stream cap.
// A failed capture records its partial prefix; it does not rewrite the bytes or
// the error returned by the underlying reader to the existing relay.
func (r *opaqueCaptureReader) Read(data []byte) (int, error) {
	n, err := r.reader.Read(data)
	r.facts.ReadBytes += int64(n)
	if n > 0 {
		r.captureBytes(data[:n])
	}
	if err != nil {
		if err == io.EOF {
			// Cancellation can make a local carrier return EOF. It cannot prove
			// the original remote byte stream reached its natural end.
			r.facts.ReadEOF = r.capture.t.ctx.Err() == nil
		} else {
			r.facts.ReadError = err.Error()
		}
		r.flush()
	}
	return n, err
}

func (r *opaqueCaptureReader) captureBytes(data []byte) {
	if r.facts.CaptureError != "" {
		return
	}
	if cap(r.body.data) == 0 && !r.body.reserve(contracts.NetworkStreamChunkBytes) {
		r.facts.CaptureError = "capture_memory_budget_exhausted"
		return
	}
	for len(data) > 0 && r.facts.CaptureError == "" {
		n := min(len(data), contracts.NetworkStreamChunkBytes-r.body.Len())
		r.body.data = append(r.body.data, data[:n]...)
		data = data[n:]
		if r.body.Len() == contracts.NetworkStreamChunkBytes {
			r.flush()
		}
	}
	// Retain the initial protocol bytes promptly without one transaction per
	// subsequent socket read. A later short tail is committed on actual exit.
	if r.facts.ChunkCount == 0 {
		r.flush()
	}
}

func (r *opaqueCaptureReader) flush() {
	if r.body.Len() == 0 || r.facts.CaptureError != "" {
		return
	}
	c := r.capture
	metadata := opaqueChunkMetadata{NetworkTransportIdentity: c.identity, Version: 1,
		OriginalDestination: c.t.originalDestination(), ApplicationEndpoint: c.t.applicationEndpoint, StreamLayer: c.t.opaqueLayer, TLSApplication: c.t.opaqueTLS, Direction: r.facts.Direction,
		Sequence: r.facts.ChunkCount + 1, Offset: r.facts.CommittedBytes, Size: int64(r.body.Len()),
		PayloadHash: digest.Hash(r.body.Bytes()), PreviousHash: r.facts.LastMetadataHash, At: store.Now()}
	if metadata.Direction == "device_to_upstream" && metadata.Sequence == 1 && metadata.Offset == 0 {
		metadata.RequestDomainExclusion = requestDomainExclusionForLayerPrefix(r.body.Bytes(), metadata.StreamLayer)
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		r.facts.CaptureError = "transport_metadata_encoding_failed"
		return
	}
	record := store.NetworkTransportEvidenceRecord{NetworkTransportIdentity: c.identity, Kind: "chunk",
		StreamLayer: metadata.StreamLayer, Direction: metadata.Direction, Sequence: metadata.Sequence, Offset: metadata.Offset,
		Size: metadata.Size, PayloadHash: metadata.PayloadHash, MetadataHash: digest.Hash(raw), PreviousHash: metadata.PreviousHash,
		RequestDomainExclusion: metadata.RequestDomainExclusion}
	committed, err := c.publish(record, store.NetworkTransportChunkEvent,
		[]evidence.StageWrite{{Kind: "network_transport_bytes", Body: r.body.Bytes()}, {Kind: "network_transport_chunk", Body: raw}})
	if err != nil {
		r.facts.CaptureError = "transport_evidence_publication_failed"
		return
	}
	if metadata.Direction == "device_to_upstream" && metadata.Sequence == 1 {
		c.initial = &committed
	}
	r.facts.CommittedBytes += metadata.Size
	r.facts.ChunkCount++
	r.facts.LastMetadataHash = record.MetadataHash
	r.body.data = r.body.data[:0]
}

func (r *opaqueCaptureReader) finish(written int64, copyErr error) opaqueDirectionFacts {
	r.flush() // io.Copy may stop on a destination error without another Read.
	r.body.close()
	r.facts.RelayedBytes = written
	if copyErr != nil {
		r.facts.CopyError = copyErr.Error()
	}
	r.facts.AllObservedBytesPersisted = r.facts.CaptureError == "" && r.facts.ReadBytes == r.facts.CommittedBytes
	return r.facts
}

func (c *opaqueCapture) publish(record store.NetworkTransportEvidenceRecord, kind string, writes []evidence.StageWrite) (store.NetworkTransportEvidenceRecord, error) {
	// Stop closes sockets but does not discard already observed bytes. Accepted
	// evidence retains the publisher's normal real-commit/drain semantics.
	_, release, err := c.t.n.Evidence.PutStagePinned(context.Background(), c.identity.WorkspaceID, writes,
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			record.EvidenceRefs = make([]string, len(items))
			var expiration time.Time
			for index, item := range items {
				record.EvidenceRefs[index] = item.EvidenceID
				actual, err := time.Parse(time.RFC3339Nano, item.ExpiresAt)
				if err != nil {
					return nil, nil, err
				}
				if expiration.IsZero() || actual.Before(expiration) {
					expiration = actual
					record.ExpiresAt = item.ExpiresAt
				}
			}
			guard := store.Doc{Kind: "binding", ID: c.identity.BindingID, Workspace: c.identity.WorkspaceID, ReadOnly: true,
				Check: func(raw json.RawMessage) error {
					var binding contracts.Binding
					if contracts.DecodeJSON(raw, &binding) != nil || !c.identity.MatchesBinding(c.identity.WorkspaceID, binding) ||
						binding.State != "active" && binding.State != "draining" && binding.State != "unresolved" {
						return errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: opaque_capture.publish.1")
					}
					return nil
				}}
			return []store.Doc{guard}, []store.EventData{{Workspace: c.identity.WorkspaceID, Kind: kind, Subject: c.identity.BindingID, Data: record}}, nil
		})
	if err == nil {
		// The same transaction created the immutable reference event and bumped
		// retention's revision; a permanent in-memory pin is unnecessary.
		release()
	}
	return record, err
}

type opaqueRetirementMetadata struct {
	store.NetworkTransportIdentity
	Version             int                  `json:"version"`
	OriginalDestination string               `json:"originalDestination,omitempty"`
	ApplicationEndpoint string               `json:"applicationEndpoint,omitempty"`
	StreamLayer         string               `json:"streamLayer"`
	TLSApplication      *opaqueTLSLayer      `json:"tlsApplication,omitempty"`
	At                  string               `json:"at"`
	DeviceToUpstream    opaqueDirectionFacts `json:"deviceToUpstream"`
	UpstreamToDevice    opaqueDirectionFacts `json:"upstreamToDevice"`
	Cancelled           bool                 `json:"cancelled"`
	ProtocolDecoded     bool                 `json:"protocolDecoded"`
	RelayTerminal       string               `json:"relayTerminal,omitempty"`
}

func (c *opaqueCapture) retire(outbound, inbound opaqueDirectionFacts, terminal string) {
	metadata := opaqueRetirementMetadata{c.identity, 1, c.t.originalDestination(), c.t.applicationEndpoint, c.t.opaqueLayer, c.t.opaqueTLS, store.Now(), outbound, inbound, c.t.ctx.Err() != nil, false, terminal}
	raw, err := json.Marshal(metadata)
	if err == nil {
		var committed store.NetworkTransportEvidenceRecord
		committed, err = c.publish(store.NetworkTransportEvidenceRecord{NetworkTransportIdentity: c.identity, Kind: "retirement", StreamLayer: c.t.opaqueLayer, MetadataHash: digest.Hash(raw)},
			store.NetworkTransportRetiredEvent, []evidence.StageWrite{{Kind: "network_transport_retirement", Body: raw}})
		if err == nil && c.initial != nil && outbound.CaptureError == "" && inbound.CaptureError == "" {
			c.t.mu.Lock()
			c.t.opaqueArchive = &opaqueRetirementArchive{Initial: *c.initial, Retirement: committed}
			c.t.mu.Unlock()
		}
	}
	if err != nil || outbound.CaptureError != "" || inbound.CaptureError != "" {
		// The opaque coverage gap already exists. This separate fixed diagnostic
		// explains missing raw evidence without changing forwarding or coverage.
		if err := c.t.n.DB.Append(context.Background(), c.identity.WorkspaceID, "network.transport_capture_failed", c.identity.BindingID,
			map[string]any{"tunnelId": c.identity.TunnelID, "nativeConnectionId": c.identity.NativeConnectionID, "reason": "opaque_raw_evidence_incomplete"}); err != nil {
			c.t.c.binding.stop()
		}
	}
}

// TransportEvidenceRefs returns the immutable prefix and preapplication facts
// belonging to this exact attempt. A failed cleanup can still hand off its proven partial bytes;
// no terminal event is invented and no missing future publication is implied.
func (n *Netplane) TransportEvidenceRefs(ctx context.Context, workspace, bindingID, sessionID, device, run, attempt string) ([]string, error) {
	refs := []string{}
	_, _, err := n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		var binding contracts.Binding
		if _, err := n.DB.GetInWorkspace(read, "binding", bindingID, workspace, &binding); err != nil {
			return nil, err
		}
		if binding.BindingID != bindingID || binding.SessionID != sessionID || binding.DeviceID != device || binding.OwnerScope != "run" || binding.OwnerID != run || binding.AttemptID != attempt {
			return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: opaque_capture.TransportEvidenceRefs.1")
		}
		seen := map[string]bool{}
		sequences := map[string]int64{}
		offsets := map[string]int64{}
		hashes := map[string]string{}
		identities := map[string]string{}
		layers := map[string]string{}
		retired := map[string]bool{}
		var after, through int64
		for {
			page, high, more, err := n.DB.NetworkTransportEvidencePage(read, workspace, bindingID, after, through, 100)
			if err != nil {
				return nil, err
			}
			through = high
			for _, event := range page {
				r := event.Record
				if !r.MatchesBinding(workspace, binding) {
					return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: opaque_capture.TransportEvidenceRefs.2")
				}
				if r.Kind == "native_tcp_retirement" {
					if n.AndroidCapture == nil {
						return nil, errors.New("NETWORK_NATIVE_TCP_REFERENCE_INVALID")
					}
					if _, err := n.verifyNativeTCPRetirement(read, workspace, binding, r); err != nil {
						return nil, err
					}
					for _, ref := range r.EvidenceRefs {
						if !seen[ref] {
							refs = append(refs, ref)
							seen[ref] = true
						}
					}
					after = event.Sequence
					continue
				}
				if r.Kind == "tcp_host_retirement" {
					if _, err := n.verifyTCPHostReceipt(read, workspace, r); err != nil {
						return nil, err
					}
					for _, ref := range r.EvidenceRefs {
						if !seen[ref] {
							refs = append(refs, ref)
							seen[ref] = true
						}
					}
					after = event.Sequence
					continue
				}
				if previous, ok := identities[r.TunnelID]; ok && (previous != r.NativeConnectionID || layers[r.TunnelID] != r.StreamLayer) || retired[r.TunnelID] {
					return nil, errors.New("NETWORK_TRANSPORT_IDENTITY_CHANGED")
				}
				identities[r.TunnelID] = r.NativeConnectionID
				layers[r.TunnelID] = r.StreamLayer
				if r.Kind == "chunk" {
					key := r.TunnelID + ":" + r.Direction
					if r.Sequence != sequences[key]+1 || r.Offset != offsets[key] || r.PreviousHash != hashes[key] {
						return nil, errors.New("NETWORK_TRANSPORT_SEQUENCE_GAP")
					}
					sequences[key], offsets[key], hashes[key] = r.Sequence, r.Offset+r.Size, r.MetadataHash
				} else {
					retired[r.TunnelID] = true
				}
				for index, ref := range r.EvidenceRefs {
					var item contracts.EvidenceItem
					if _, err := n.DB.GetInWorkspace(read, "evidence", ref, workspace, &item); err != nil {
						return nil, err
					}
					hash, kind := r.MetadataHash, "network_transport_retirement"
					if r.Kind == "chunk" {
						kind = "network_transport_chunk"
						if index == 0 {
							hash, kind = r.PayloadHash, "network_transport_bytes"
							if item.Size != strconv.FormatInt(r.Size, 10) {
								return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
							}
						}
					}
					if item.EvidenceID != ref || item.WorkspaceID != workspace || item.Hash != hash || item.Kind != kind {
						return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
					}
					if !seen[ref] {
						refs = append(refs, ref)
						seen[ref] = true
					}
				}
				after = event.Sequence
			}
			if !more {
				phaseRefs, err := n.preapplicationGapEvidenceRefs(read, workspace, binding)
				for _, ref := range phaseRefs {
					if !seen[ref] {
						refs = append(refs, ref)
						seen[ref] = true
					}
				}
				return nil, err
			}
		}
	})
	return refs, err
}
