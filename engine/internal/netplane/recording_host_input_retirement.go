package netplane

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A host parser can close after acknowledging the native cut, including while
// the boundary writer is queued. Join that owner's original EOF and retirement
// publication; never take a new cut or treat close itself as input evidence.
func (n *Netplane) revalidateRecordingHostInputs(ctx context.Context, binding contracts.Binding, prefix recordingHostPrefix, leases []recordingHostInputLease, retired map[string]store.NetworkTransportEvidenceRecord) error {
	for _, input := range leases {
		domain := prefix.Domains[input.domainIndex]
		id := domain.Native.ConnectionID
		if _, joined := retired[id]; joined {
			continue // the checked receipt is immutable and no live reader remains
		}
		err := revalidateRecordingLiveHostInput(input)
		if err == nil {
			continue
		}
		root := input.physicalOwner()
		if recordingSourceEnding(root) || input.owner != root && recordingSourceEnding(input.owner) {
			record, joinErr := n.joinRecordingHostInputRetirement(ctx, binding, prefix.Producer, domain, input)
			if joinErr == nil {
				retired[id] = record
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

func (n *Netplane) joinRecordingHostInputRetirement(ctx context.Context, binding contracts.Binding, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, input recordingHostInputLease) (store.NetworkTransportEvidenceRecord, error) {
	root := input.physicalOwner()
	if root.id != domain.Cut.SourceID || root.nativeConnectionID != domain.Native.ConnectionID {
		return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("closing host owner changed")
	}
	// A local parser hold must not prevent its original close from joining.
	// The producer still holds the native cut and the immutable wire, parser
	// and admissions must all match afterward, even if a callback was pending.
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
	return n.recordingHostInputRetirement(ctx, cut.WorkspaceID, binding, cut, domain, through)
}

// Both the live coordinator and archived reader consume the same original
// retirement publication. The saved live cut remains the boundary input;
// the receipt confirms it, without adding any request to that boundary.
func (n *Netplane) recordingHostInputRetirement(ctx context.Context, workspace string, binding contracts.Binding, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, through int64) (store.NetworkTransportEvidenceRecord, error) {
	retired := recordingHostInputDomain{Native: domain.Native}
	if err := n.prepareRecordingRetiredHost(ctx, workspace, binding, cut, &retired, through); err != nil {
		return store.NetworkTransportEvidenceRecord{}, err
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
			joined.Child != nil && recordingRetiredProtocolMatches(saved.Cut, saved.Live, joined.Child) {
			return retired.RetiredHost.HostReceipt, nil
		}
	}
	return store.NetworkTransportEvidenceRecord{}, recordingPrefixError("retired host changed the held protocol input")
}

func (n *Netplane) verifyRecordingHostInputRetirements(ctx context.Context, workspace string, binding contracts.Binding, prefix recordingHostPrefix, records []store.NetworkTransportEvidenceRecord, through int64) ([]string, error) {
	if len(records) == 0 {
		return nil, nil
	}
	live := make(map[string]int)
	for i, domain := range prefix.Domains {
		if domain.Live != nil || domain.Connect != nil {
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
		original, err := n.recordingHostInputRetirement(ctx, workspace, binding, prefix.Producer, prefix.Domains[i], through)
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
