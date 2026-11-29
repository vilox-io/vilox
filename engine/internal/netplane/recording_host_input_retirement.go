package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

func recordingDrainingStopCut(domain recordingHostInputDomain) bool {
	source := domain.Native.Current
	live := domain.Live
	return source != nil && source.InputPrefixState == "carrier" && source.HostAssociation == "connected" &&
		source.PendingReadID != "" && source.PendingReadDisposition == "pending_read_to_next_observation_epoch" &&
		source.PrecutSendID == "" && domain.Connect == nil && domain.PlanSourceScope == nil &&
		live != nil && live.HTTP2 != nil && live.HTTP2.Pending == nil && live.TLS != nil &&
		!live.TerminalInput && verifyHTTP2LivePrefix(domain.Cut, *live)
}

// A draining response can end the parser while the native gate still holds
// the input. At stop, a held next-epoch read can explain why the later
// retirement has a larger wire frontier. Only the original acknowledged
// prefix belongs to the recording.
func (n *Netplane) recordingDrainingStopRead(ctx context.Context, owner hostCaptureReadOwner, cut, release hostCaptureCheckpointReceipt, domain recordingHostInputDomain, ref hostCaptureTCPEventRef, event iossimcapture.Event) (hostCaptureTCPEventRef, error) {
	var observed hostCaptureTCPEventRef
	if !recordingDrainingStopCut(domain) || event.Data["connectionID"] != domain.Native.ConnectionID ||
		event.Data["disposition"] != "handed_to_pump" || ref.Sequence <= cut.SealSequence || ref.Sequence >= release.Released.Sequence {
		return observed, nil
	}
	source := *domain.Native.Current
	next := cut.SealSequence + 1
	for _, page := range owner.SourceCursor.SourcePages {
		if page.Through < next {
			continue
		}
		if page.First >= ref.Sequence {
			break
		}
		loaded, err := n.readHostCaptureSourcePage(ctx, owner.WorkspaceID, page.EvidenceID)
		if err != nil {
			return hostCaptureTCPEventRef{}, err
		}
		if loaded.item.Hash != page.SHA256 {
			return hostCaptureTCPEventRef{}, recordingPrefixError("draining stop page changed")
		}
		for _, original := range loaded.events {
			if original.Sequence <= cut.SealSequence || original.Sequence >= ref.Sequence {
				continue
			}
			if original.Sequence != next {
				return hostCaptureTCPEventRef{}, recordingPrefixError("draining stop journal gap")
			}
			next++
			if original.Data["connectionID"] != source.ConnectionID {
				continue
			}
			name, _ := original.Data["event"].(string)
			if name != "client_read_observed" {
				if strings.HasPrefix(name, "client_") || name == "flow_closed" || name == "ingress_connected" {
					return hostCaptureTCPEventRef{}, nil
				}
				continue
			}
			issued, ie := nativeCheckpointUint(original, "issuedEpoch")
			epoch, ee := nativeCheckpointUint(original, "observationEpoch")
			ordinal, oe := nativeCheckpointUint(original, "observationOrdinal")
			start, se := nativeCheckpointUint(original, "byteStart")
			end, en := nativeCheckpointUint(original, "byteEnd")
			sourceEpoch, pe := nativeCheckpointUint(original, "sourceEpoch")
			if observed.EventID != "" || ie != nil || ee != nil || oe != nil || se != nil || en != nil || pe != nil ||
				original.Data["checkpointContract"] != iossimcapture.CheckpointContract ||
				original.Data["readID"] != source.PendingReadID || original.Data["reservationID"] != source.ReservationID ||
				sourceEpoch != source.SourceEpoch || issued != source.PendingReadIssuedEpoch || epoch != cut.NextEpoch ||
				ordinal <= cut.MarkerOrdinal || start != source.ObservedOffset || end <= start ||
				original.Data["nativeEOF"] != false || original.Data["errorDomain"] != nil || original.Data["errorCode"] != nil {
				return hostCaptureTCPEventRef{}, nil
			}
			id := fmt.Sprintf("%s:%s:%s:%d", owner.ID, owner.Configuration.Generation, cut.JournalID, original.Sequence)
			event, item, err := n.loadHostCaptureSourceEvent(ctx, owner.WorkspaceID, owner, cut.JournalID, original.Sequence, id, page.EvidenceID)
			if err != nil {
				return hostCaptureTCPEventRef{}, err
			}
			observed, err = hostRecordingReservationRef(event, id, item)
			if err != nil {
				return hostCaptureTCPEventRef{}, err
			}
		}
	}
	if next != ref.Sequence {
		return hostCaptureTCPEventRef{}, recordingPrefixError("draining stop journal gap")
	}
	return observed, nil
}

func (n *Netplane) releasedRecordingDrainingStopRead(ctx context.Context, cut, release hostCaptureCheckpointReceipt, domain recordingHostInputDomain) (hostCaptureTCPEventRef, error) {
	if !recordingDrainingStopCut(domain) {
		return hostCaptureTCPEventRef{}, nil
	}
	owner, err := n.recordingHistoricalHostOwner(ctx, cut.WorkspaceID, cut)
	if err != nil {
		return hostCaptureTCPEventRef{}, err
	}
	for _, ref := range release.SourceReleases {
		event, err := n.loadHostCaptureCheckpointEvent(ctx, owner, ref, cut.CheckpointID, "checkpoint_source_released")
		if err != nil {
			return hostCaptureTCPEventRef{}, err
		}
		if event.Data["connectionID"] == domain.Native.ConnectionID {
			return n.recordingDrainingStopRead(ctx, owner, cut, release, domain, ref, event)
		}
	}
	return hostCaptureTCPEventRef{}, nil
}

// The HTTP server can finish its speculative read while the native input cut
// is still held. This proves that the original read ended without changing
// the request prefix; it is neither a connection close nor a new cut.
type recordingHTTP1ReadContinuation struct {
	NativeID string                `json:"nativeId"`
	SourceID string                `json:"sourceId"`
	Read     tlsHTTP1ReadInterrupt `json:"read"`
}

func (p *recordingHTTP1ReadContinuation) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || !tlsHTTP1InterruptEntryFieldsPresent(fields["read"]) {
		return recordingPrefixError("HTTP/1 read continuation fields")
	}
	type continuation recordingHTTP1ReadContinuation
	return contracts.DecodeJSON(raw, (*continuation)(p))
}

func recordingHTTP1ContinuationEntries(d recordingHostInputDomain, p recordingHTTP1ReadContinuation) []tlsHTTP1ReadInterrupt {
	if d.Connect != nil || d.Live == nil || d.Live.HTTP1 == nil || d.Live.HTTP2 != nil || d.Live.TerminalInput || d.Live.TLS == nil ||
		p.NativeID != d.Native.ConnectionID || p.SourceID != d.Cut.SourceID || !recordingTLSApplicationPrefix(d.Live.TLS, d.Cut) {
		return nil
	}
	a, e := d.Live.TLS, p.Read
	if a.ApplicationReader != "http" || e.ParserRead != a.ParserRead || e.ApplicationRead.Ticket != a.ApplicationRead || e.WireRead.Ticket != a.WireRead || e.Wire != a.Wire || e.Application != a.Application || e.RecordSequence != a.RecordSequence {
		return nil
	}
	var entries []tlsHTTP1ReadInterrupt
	if a.HTTP1Interrupts != nil {
		entries = a.HTTP1Interrupts.Entries
	}
	entries = append(slices.Clone(entries), e)
	count := uint64(len(entries))
	if int64(count) > d.Live.HTTP1.AdmittedRequests || !verifyTLSHTTP1InterruptInventory(&tlsHTTP1InterruptInventory{Contract: "go_tls_http1_joined_read_interrupts_v1", DomainID: p.SourceID, WireErrors: count, ApplicationErrors: count, Entries: entries}, a.Wire, a.Application) {
		return nil
	}
	return entries
}

func confirmRecordingHTTP1ReadContinuation(ctx context.Context, d recordingHostInputDomain, input recordingHostInputLease) (*recordingHTTP1ReadContinuation, error) {
	root := input.physicalOwner()
	if input.connect != nil || root != input.owner || input.lease == nil || d.Live == nil || d.Live.HTTP1 == nil || d.Live.TLS == nil || d.Live.TerminalInput {
		return nil, nil
	}
	tlsOwner, httpOwner, err := root.recordingInputOwners(input.cut)
	if err != nil || tlsOwner != input.lease.owner || httpOwner == nil {
		return nil, err
	}
	root.mu.Lock()
	raw := append([]error(nil), root.wireReadErrors...)
	root.mu.Unlock()
	pending, ending := recordingReadQualification(root, raw)
	if ending || !pending && len(raw) <= len(input.wireReadErrors) {
		return nil, nil
	}
	_, readErrors, ending, err := awaitRecordingSourceWire(ctx, root, input.cut.HostWire)
	if err != nil || ending || len(readErrors) != len(input.wireReadErrors)+1 || !slices.Equal(readErrors[:len(input.wireReadErrors)], input.wireReadErrors) {
		return nil, err
	}
	tlsOwner.mu.Lock()
	history := tlsOwner.http1InterruptInventoryLocked()
	clean := !tlsOwner.closed && !tlsOwner.wireEOFSeen && !tlsOwner.appEOFSeen && tlsOwner.ownerErr == nil && tlsOwner.ctx != nil && tlsOwner.ctx.Err() == nil && tlsOwner.deadlineChanges == 0
	unchanged := checkpointPrefix(tlsOwner.wireBytes, tlsOwner.wire) == d.Live.TLS.Wire && checkpointPrefix(tlsOwner.appBytes, tlsOwner.application) == d.Live.TLS.Application && tlsOwner.recordSequence == d.Live.TLS.RecordSequence
	tlsOwner.mu.Unlock()
	if !clean || !unchanged || history == nil || history.DomainID != d.Cut.SourceID || len(history.Entries) != len(readErrors) {
		return nil, nil
	}
	proof := &recordingHTTP1ReadContinuation{NativeID: d.Native.ConnectionID, SourceID: d.Cut.SourceID, Read: history.Entries[len(history.Entries)-1]}
	if !slices.Equal(recordingHTTP1ContinuationEntries(d, *proof), history.Entries) {
		return nil, nil
	}
	if err = httpOwner.revalidateHTTP1Checkpoint(d.Live.HTTP1, input.facts.tickets, d.Cut.SourceID); err != nil {
		return nil, err
	}
	// Nothing may be appended by a different reader while the joined
	// continuation is being checked. The native cut is still held.
	root.mu.Lock()
	defer root.mu.Unlock()
	wire := root.wire.Snapshot()
	if root.closed || root.retirementStarted || root.liveTLS != tlsOwner || root.liveHTTP != httpOwner || wire.ReadEOF || wire.ReadBytes != input.cut.HostWire.Bytes || wire.ReadSHA256 != input.cut.HostWire.SHA256 || !slices.Equal(root.wireReadErrors, readErrors) {
		return nil, nil
	}
	return proof, nil
}

// A host parser can close after acknowledging the native cut, including while
// the boundary writer is queued. Join that owner's original EOF and retirement
// publication; never take a new cut or treat close itself as input evidence.
func (n *Netplane) revalidateRecordingHostInputs(ctx context.Context, binding contracts.Binding, recording store.NetworkRecordingDocument, prefix recordingHostPrefix, leases []recordingHostInputLease, retired map[string]store.NetworkTransportEvidenceRecord, reads map[string]recordingHTTP1ReadContinuation, draining map[string]recordingHostInputLease, allowStartRecut bool) error {
	for _, input := range leases {
		domain := prefix.Domains[input.domainIndex]
		id := domain.Native.ConnectionID
		if _, joined := retired[id]; joined {
			continue // the checked receipt is immutable and no live reader remains
		}
		if _, waiting := draining[id]; waiting {
			continue // the release still requires the original retirement receipt
		}
		if input.isRecordingPlanSourceScopeLease() {
			if err := revalidateRecordingPlanSourceScopeLease(binding, recording, prefix, domain, input); err != nil {
				return err
			}
			continue
		}
		err := revalidateRecordingLiveHostInput(ctx, input)
		if err == nil {
			continue
		}
		if proof, continuationErr := confirmRecordingHTTP1ReadContinuation(ctx, domain, input); proof != nil {
			if old, exists := reads[id]; exists && old != *proof {
				return recordingPrefixError("HTTP/1 read continuation changed")
			}
			reads[id] = *proof
			continue
		} else if continuationErr != nil {
			err = errors.Join(err, continuationErr)
		}
		root := input.physicalOwner()
		if recordingSourceEnding(root) || input.owner != root && recordingSourceEnding(input.owner) {
			if input.owner == root && input.connect == nil && input.lease != nil &&
				domain.Live != nil && domain.Live.TLS != nil && domain.Live.HTTP2 != nil {
				// The original HTTP/2 close may be draining the carrier's
				// EOF, which the native hold has paused. Keep the accepted
				// cut and join its retirement before publishing the release.
				draining[id] = input
				continue
			}
			// A parser can enter retirement after preparing its prefix. The
			// uncommitted start has the same native read dependency here as
			// during inventory. Resolve it outside the gate before recutting.
			if allowStartRecut {
				if recut := recordingStartRetirementRecut(root, domain.Native); recut != nil {
					return recut
				}
			}
			record, joinErr := n.joinRecordingHostInputRetirement(ctx, binding, recording, prefix.Producer, domain, input)
			if joinErr == nil {
				retired[id] = record
				delete(reads, id)
				continue
			}
			err = errors.Join(err, joinErr)
		}
		code, _, _ := strings.Cut(err.Error(), "\n")
		wire := root.wire.Snapshot()
		detail := fmt.Sprintf("checkpoint=%s native=%s source=%s W=%d C=%d code=%s", prefix.Producer.CheckpointID, id, root.id, wire.ReadBytes, domain.Cut.HostWire.Bytes, code)
		var h2Failure *http2CheckpointError
		if errors.As(err, &h2Failure) {
			detail += " " + h2Failure.detail
		}
		return errors.Join(err, root.event("network.recording_input_checkpoint_failed", "failed", detail))
	}
	return nil
}

func (n *Netplane) joinRecordingHostInputRetirement(ctx context.Context, binding contracts.Binding, recording store.NetworkRecordingDocument, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, input recordingHostInputLease) (store.NetworkTransportEvidenceRecord, error) {
	root := input.physicalOwner()
	if root.id != domain.Cut.SourceID || root.nativeConnectionID != domain.Native.ConnectionID {
		return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("closing host owner changed")
	}
	// A local parser hold must not prevent its original close from joining.
	// The retirement must confirm the exact saved cut, even if the producer
	// has since released it.
	input.releaseCut()
	select {
	case <-ctx.Done():
		return store.NetworkTransportEvidenceRecord{}, ctx.Err()
	case <-root.retirementDone:
	}
	seq, err := n.DB.Seq(ctx)
	if err != nil {
		return store.NetworkTransportEvidenceRecord{}, err
	}
	through, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return store.NetworkTransportEvidenceRecord{}, err
	}
	return n.recordingHostInputRetirement(ctx, cut.WorkspaceID, binding, recording, cut, domain, through)
}

// Both the live coordinator and archived reader consume the same original
// retirement publication. The saved live cut remains the boundary input;
// the receipt confirms it, without adding any request to that boundary.
func (n *Netplane) recordingHostInputRetirement(ctx context.Context, workspace string, binding contracts.Binding, recording store.NetworkRecordingDocument, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, through int64) (store.NetworkTransportEvidenceRecord, error) {
	retired := recordingHostInputDomain{Native: domain.Native, PlanSourceScope: domain.PlanSourceScope}
	if err := n.prepareRecordingRetiredHost(ctx, workspace, binding, cut, &retired, through); err != nil {
		return store.NetworkTransportEvidenceRecord{}, err
	}
	if retired.PlanSourceScope == nil {
		scope, err := n.recordingPlanSourceScopeForRetiredHost(ctx, Session{WorkspaceID: workspace, DeviceID: binding.DeviceID, SessionID: binding.SessionID}, binding, recording, cut, retired, retired.RetiredHost)
		if err != nil {
			return store.NetworkTransportEvidenceRecord{}, err
		}
		retired.PlanSourceScope = scope
	}
	if retired.PlanSourceScope != nil {
		proof := retired.PlanSourceScope.RequestProof
		if domain.PlanSourceScope != nil && !reflect.DeepEqual(domain.PlanSourceScope, retired.PlanSourceScope) ||
			retired.RetiredHost == nil || retired.RetiredHost.Host == nil || retired.RetiredHost.Host.Wire == nil ||
			len(proof) == 0 ||
			retired.PlanSourceScope.WireOffset+int64(len(proof)) > int64(len(retired.RetiredHost.Host.Wire.Prefix)) ||
			!bytes.Equal(retired.RetiredHost.Host.Wire.Prefix[retired.PlanSourceScope.WireOffset:retired.PlanSourceScope.WireOffset+int64(len(proof))], proof) {
			return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("retired plan source scope changed")
		}
		return retired.RetiredHost.HostReceipt, nil
	}
	p := recordingRetiredInput(retired)
	samePublications := slices.EqualFunc(domain.Publications, retired.Publications, func(a, b store.NetworkRequestPublication) bool { return reflect.DeepEqual(a, b) })
	if p == nil || retired.Cut != domain.Cut || !samePublications {
		return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("retired host changed the held input or publications")
	}
	if live := domain.Live; live != nil && domain.Connect == nil && p.Connect == nil {
		if recordingRetiredProtocolMatches(domain.Cut, *live, p) {
			return retired.RetiredHost.HostReceipt, nil
		}
	} else if saved, joined := domain.Connect, p.Connect; saved != nil && joined != nil && domain.Live == nil {
		if saved.PhysicalSource == joined.PhysicalSource && saved.ParentTunnelID == joined.ParentTunnelID && saved.TunnelID == joined.TunnelID &&
			saved.Authority == joined.Authority && saved.Status == joined.Status && reflect.DeepEqual(saved.Handoff, joined.Handoff) &&
			saved.Input.Input == (inputCheckpointPrefix{Bytes: joined.Input.ReadBytes, SHA256: joined.Input.ReadSHA256}) &&
			saved.Input.Combined == (inputCheckpointPrefix{Bytes: joined.Input.CombinedBytes, SHA256: joined.Input.CombinedSHA256}) &&
			saved.Live != nil && joined.Child != nil && recordingRetiredProtocolMatches(saved.Cut, *saved.Live, joined.Child) {
			return retired.RetiredHost.HostReceipt, nil
		}
	}
	return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("retired host changed the held protocol input")
}

func (n *Netplane) verifyRecordingHostInputRetirements(ctx context.Context, workspace string, binding contracts.Binding, recording store.NetworkRecordingDocument, prefix recordingHostPrefix, records []store.NetworkTransportEvidenceRecord, through int64) ([]string, error) {
	if len(records) == 0 {
		return nil, nil
	}
	live := make(map[string]int)
	for i, domain := range prefix.Domains {
		if domain.Live != nil || domain.Connect != nil || domain.PlanSourceScope != nil {
			live[domain.Native.ConnectionID] = i
		}
	}
	var refs []string
	for _, record := range records {
		i, present := live[record.NativeConnectionID]
		if !present {
			return nil, recordingPrefixError("duplicate or unowned host input retirement")
		}
		delete(live, record.NativeConnectionID)
		original, err := n.recordingHostInputRetirement(ctx, workspace, binding, recording, prefix.Producer, prefix.Domains[i], through)
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(original, record) {
			return nil, recordingPrefixError("host input retirement reference changed")
		}
		refs = append(refs, record.EvidenceRefs...)
	}
	return refs, nil
}

func recordingRetiredProtocolMatches(cut inputCheckpointCut, live liveInputCheckpointFacts, retired *retiredProtocolInputFacts) bool {
	if live.Status != "acknowledged" || live.Reason != "" || live.DomainID != cut.SourceID || retired.DomainID != live.DomainID ||
		retired.Wire != cut.HostWire || (live.TLS == nil) != (retired.TLS == nil) {
		return false
	}
	if retired.ReadEnd == "deadline" {
		// A graceful HTTP/2 shutdown can interrupt the original idle TLS
		// reader between the live acknowledgement and commit. Only its joined,
		// zero-byte return at the same record header can confirm that cut.
		before, after := live.TLS, retired.TLS
		if live.HTTP2 == nil || retired.HTTP2 == nil || before == nil || after == nil ||
			before.TerminalInput || !before.NextHeaderDemand || before.ApplicationReader != "http" ||
			!retired.OwnedReadInterrupt || !after.OwnedReadInterrupt || !after.PriorReadErrorsAbsent || !verifyTLSRetiredInput(after) ||
			after.ReadEnd != "deadline" || after.ApplicationRead != retired.Read || before.ParserRead != retired.Read.Ticket ||
			after.WireRead.Error != retired.Read.Error {
			return false
		}
	} else if retired.ReadEnd != "eof" || retired.OwnedReadInterrupt {
		return false
	}
	if before, after := live.TLS, retired.TLS; before != nil {
		if !recordingTLSApplicationPrefix(before, cut) || before.Application != after.Application || before.RecordSequence != after.RecordSequence ||
			!reflect.DeepEqual(before.HTTP1Interrupts, after.HTTP1Interrupts) {
			return false
		}
		if before.TerminalInput {
			eof := before.InputEOF
			if eof.ApplicationReader != after.ApplicationReader || eof.ApplicationRead != after.ApplicationRead || eof.WireRead != after.WireRead {
				return false
			}
		} else if before.ApplicationReader != after.ApplicationReader || before.ParserRead != after.ParserRead ||
			before.ApplicationRead != after.ApplicationRead.Ticket || before.WireRead != after.WireRead.Ticket {
			return false
		}
	} else if live.Plaintext == nil || *live.Plaintext != retired.Client {
		return false
	}
	if before, after := live.HTTP2, retired.HTTP2; before != nil && after != nil {
		// Response completion is not an input fact. Require the same parsed
		// request frames and admissions, including each request's END_STREAM.
		return before.Pending == nil && before.Client == after.Client && before.ServerAckBytes == after.ServerAckBytes &&
			before.Frames.IncomingFrames == after.Frames.IncomingFrames && before.ParsedSHA256 == after.ParsedSHA256 &&
			slices.Equal(before.Frames.RequestResets, after.Frames.RequestResets) &&
			before.AcknowledgedSHA256 == after.AcknowledgedSHA256 && slices.Equal(before.Streams, after.Streams) &&
			(before.PlaintextReadTicket == 0 || before.PlaintextReadTicket == retired.Read.Ticket)
	}
	if before, after := live.HTTP1, retired.HTTP1; before != nil && after != nil {
		return before.ClientBytes == after.ClientBytes && before.ClientSHA256 == after.ClientSHA256 &&
			before.ParsedRequests == after.ParsedRequests && before.AdmittedRequests == after.AdmittedRequests &&
			before.ParsedSHA256 == after.ParsedSHA256 && before.AcknowledgedSHA256 == after.AcknowledgedSHA256
	}
	return live.HTTP2Unstarted != nil && live.EmptyApplicationPrefix && retired.HTTP2 != nil && retired.HTTP2.PrefaceUnstarted
}
