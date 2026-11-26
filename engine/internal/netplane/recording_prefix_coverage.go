package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

type recordingPrefixBoundary struct {
	Event   store.NetworkRecordingBoundaryEvent
	Proof   store.NetworkRecordingBoundaryProof
	Prefix  recordingHostPrefix
	Release recordingHostBoundaryRelease
}

type recordingPrefixWindow struct {
	FutureBirths      map[string]iossimcapture.Event
	LatePublications  []store.NetworkRequestPublication
	LateStreams       map[store.NetworkRequestAdmission]http2LiveRequestStream
	KnowledgeThrough  int64
	Start, Stop       recordingPrefixBoundary
	EvidenceRefs      []string
	Complete          bool
	IncompleteReasons []string
}

func (w *recordingPrefixWindow) markIncomplete(reason string) {
	w.Complete = false
	if reason != "" && !slices.Contains(w.IncompleteReasons, reason) {
		w.IncompleteReasons = append(w.IncompleteReasons, reason)
	}
}

func recordingInputDomainFailureReason(domain recordingHostInputDomain) string {
	kind := "unknown"
	detail := ""
	switch {
	case domain.Native.ReservationTerminal != nil:
		kind = "reservation_terminal"
	case domain.RetiredHost != nil:
		kind = "retired_host"
	case domain.Native.PreCarrier != nil || domain.Native.Current != nil && domain.Native.Current.emptyInputPrefix():
		kind = "empty_precarrier"
	case domain.HeldFailedDial != nil:
		kind = "held_failed_dial"
	case domain.Connect != nil:
		kind = "connect"
	case domain.PlanSourceScope != nil:
		kind = "plan_source_scope"
		if domain.PlanSourceScope.RequestAuthority != "" {
			detail = ":" + domain.PlanSourceScope.RequestAuthority
		} else {
			detail = ":" + domain.PlanSourceScope.Authority
		}
	case domain.TLSPreapplication != nil:
		kind = "tls_preapplication"
		detail = ":" + domain.TLSPreapplication.TLSPreapplicationEvidenceRef
	case domain.FailedDial != nil:
		kind = "failed_dial"
	case domain.Live != nil:
		kind = "live"
	case domain.Terminal != nil:
		kind = "terminal"
	}
	return "input_domain:" + kind + ":" + domain.Native.ConnectionID + detail
}

// Both boundaries are mandatory, including their later durable releases. A
// ThroughSeq left by an interrupted Stop is not permission to archive without
// the corresponding release proof. Current knowledge remains independently
// authoritative. A verified finite domain can resolve only its exact source
// interval; unrelated source and loss gaps still follow the original reader.
func (n *Netplane) requestRecordingWindowCoverage(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, knowledgeThrough, proofThrough int64, original *rulePlan) (requestCoverage, error) {
	window, release, err := n.readRecordingPrefixWindow(ctx, workspace, recording, knowledgeThrough, proofThrough)
	if err != nil {
		return requestCoverage{}, err
	}
	defer release()
	return n.requestVerifiedRecordingWindowCoverage(ctx, workspace, recording, &window, original)
}

// Membership and coverage may share this proof only within the snapshot that
// verified it. A different read must still establish its own knowledge cut.
func (n *Netplane) requestVerifiedRecordingWindowCoverage(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, window *recordingPrefixWindow, original *rulePlan) (requestCoverage, error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", recording.BindingID, workspace, &binding); err != nil {
		return requestCoverage{}, err
	}
	var verified *recordingPrefixWindow
	if window.Complete {
		verified = window
	}
	result, err := n.requestSourceCoverage(ctx, workspace, binding, recording.AfterSeq, *recording.ThroughSeq, window.KnowledgeThrough, original, verified)
	if err != nil {
		return requestCoverage{}, err
	}
	result.Gap = result.Gap || !window.Complete
	result.GapReasons = append(result.GapReasons, window.IncompleteReasons...)
	if result.Gap && len(result.GapReasons) == 0 {
		result.GapReasons = append(result.GapReasons, "verified_window_incomplete")
	}
	result.EvidenceRefs = append(result.EvidenceRefs, window.EvidenceRefs...)
	sort.Strings(result.EvidenceRefs)
	result.EvidenceRefs = slices.Compact(result.EvidenceRefs)
	return result, nil
}

// A comparison/matching view, never a producer receipt or a fabricated cut.
type recordingProtocolView struct {
	Retired        bool
	Retained       []byte
	Pending        *http2PendingPrefix
	CheckpointID   string
	ServerAckBytes int64
	Resolutions    []http2PrefixResolution
	DomainID       string
	Client         inputCheckpointPrefix
	Secure         bool
	HTTP2          bool
	Frames         http2RequestPrefixFacts
	Streams        []http2LiveRequestStream
	ParsedSHA256   string
}

func recordingProtocolInput(domain recordingHostInputDomain) *recordingProtocolView {
	live := domain.Live
	if domain.Connect != nil {
		live = domain.Connect.Live
	}
	if live != nil {
		v := &recordingProtocolView{DomainID: live.DomainID, Secure: live.TLS != nil}
		if h := live.HTTP2; h != nil {
			v.HTTP2 = true
			v.Retained, v.Pending, v.ServerAckBytes, v.Resolutions, v.CheckpointID = h.Retained, h.Pending, h.ServerAckBytes, h.Resolutions, h.CheckpointID
			v.Client = h.Client
			v.Frames = h.Frames
			v.Streams = h.Streams
			v.ParsedSHA256 = h.ParsedSHA256
		}
		return v
	}
	if p := recordingRetiredInput(domain); p != nil {
		if p.Connect != nil {
			p = p.Connect.Child
		}
		if p == nil {
			return nil
		}
		v := &recordingProtocolView{DomainID: p.DomainID, Client: p.Client, Secure: p.TLS != nil}
		if h := p.HTTP2; h != nil {
			v.HTTP2 = true
			v.Retired = true
			v.ServerAckBytes, v.Resolutions = h.ServerAckBytes, h.Resolutions
			v.Frames = h.Frames
			v.Streams = h.Streams
			v.ParsedSHA256 = h.ParsedSHA256
		}
		return v
	}
	return nil
}

type recordingConnectView struct {
	PhysicalSource                      store.NetworkTransportIdentity
	ParentTunnelID, TunnelID, Authority string
	Status                              int
	Handoff                             connectProtocolHandoff
	HeaderAdmissions                    []store.NetworkRequestAdmission
	ChildWire                           inputCheckpointPrefix
}

func recordingConnectInput(domain recordingHostInputDomain) *recordingConnectView {
	if p := domain.Connect; p != nil {
		return &recordingConnectView{PhysicalSource: p.PhysicalSource, ParentTunnelID: p.ParentTunnelID, TunnelID: p.TunnelID, Authority: p.Authority, Status: p.Status, Handoff: p.Handoff, HeaderAdmissions: p.HeaderAdmissions, ChildWire: p.Input.Input}
	}
	if p := recordingRetiredInput(domain); p != nil && p.Connect != nil && p.Connect.Child != nil {
		c := p.Connect
		v := &recordingConnectView{PhysicalSource: c.PhysicalSource, ParentTunnelID: c.ParentTunnelID, TunnelID: c.TunnelID, Authority: c.Authority, Status: c.Status, Handoff: c.Handoff, ChildWire: c.Child.Wire}
		for _, pub := range c.HeaderPublications {
			v.HeaderAdmissions = append(v.HeaderAdmissions, pub.Admission)
		}
		return v
	}
	return nil
}

func recordingHTTP2PrefixContinues(first, next recordingHostInputDomain) bool {
	before := recordingProtocolInput(first)
	if before == nil || !before.HTTP2 {
		return true
	}
	after := recordingProtocolInput(next)
	if after == nil && next.Terminal != nil && before.Secure {
		after = recordingHTTP2TerminalInput(before, next)
	}
	if after == nil || !after.HTTP2 || before.Secure != after.Secure {
		return false
	}
	a, b := before, after
	if !b.Retired && (len(a.Retained) > len(b.Retained) || !bytes.Equal(a.Retained, b.Retained[:len(a.Retained)])) {
		return false
	}
	if a.Pending != nil && b.ServerAckBytes >= a.Pending.EndOffset {
		resolved := false
		for _, r := range b.Resolutions {
			if r.CheckpointID == a.CheckpointID && r.Client == a.Client && r.Pending == *a.Pending && r.ResolvedThrough >= a.Pending.EndOffset && r.ResolvedThrough <= b.ServerAckBytes {
				resolved = true
			}
		}
		if !resolved {
			return false
		}
	}
	if a.DomainID != b.DomainID || a.Client.Bytes > b.Client.Bytes || a.Frames.IncomingFrames > b.Frames.IncomingFrames || a.Client.Bytes == b.Client.Bytes && (a.Client.SHA256 != b.Client.SHA256 || a.ParsedSHA256 != b.ParsedSHA256 || a.Frames.IncomingFrames != b.Frames.IncomingFrames) || len(a.Streams) > len(b.Streams) {
		return false
	}
	for index, stream := range a.Streams {
		later := b.Streams[index]
		if stream.HeadersStartOffset != later.HeadersStartOffset || stream.HeadersReadTicket != later.HeadersReadTicket || stream.StreamID != later.StreamID || stream.Origin != later.Origin || stream.Admission != later.Admission || stream.RequestSHA256 != later.RequestSHA256 || stream.RequestEndStream && !later.RequestEndStream {
			return false
		}
	}
	for _, reset := range a.Frames.RequestResets {
		if !slices.Contains(b.Frames.RequestResets, reset) {
			return false
		}
	}
	return true
}

func recordingHTTP2TerminalInput(before *recordingProtocolView, domain recordingHostInputDomain) *recordingProtocolView {
	host := domain.Terminal
	terminal := host.http2RequestPrefixForRecordingTerminal()
	if terminal == nil || !domain.Native.Terminal.hostDeliveredPrefixMatches(host) {
		return nil
	}
	var facts struct {
		Continuation *http2TerminalContinuation `json:"http2TerminalContinuation"`
	}
	if contracts.DecodeJSON(host.HTTPRetirement, &facts) != nil || facts.Continuation == nil {
		return nil
	}
	proof := facts.Continuation
	final := &proof.Final
	if proof.CheckpointID == "" || proof.CheckpointID != before.CheckpointID || proof.Prior != before.Client ||
		final.DomainID != host.TunnelID || final.Client != (inputCheckpointPrefix{Bytes: terminal.ClientBytes, SHA256: terminal.ClientSHA256}) ||
		final.Frames.IncomingFrames != terminal.IncomingFrames ||
		final.Frames.AdmittedRequestStreams != terminal.AdmittedRequestStreams ||
		!slices.Equal(final.Frames.RequestResets, terminal.RequestResets) {
		return nil
	}
	admissions := make([]store.NetworkRequestAdmission, 0, len(domain.Publications))
	for _, publication := range domain.Publications {
		admissions = append(admissions, publication.Admission)
	}
	if !verifyHTTP2RetiredPrefix(final, admissions) {
		return nil
	}
	return &recordingProtocolView{DomainID: final.DomainID, Client: final.Client, Secure: true, HTTP2: true, Retired: true,
		ServerAckBytes: final.ServerAckBytes, Resolutions: final.Resolutions, Frames: final.Frames, Streams: final.Streams, ParsedSHA256: final.ParsedSHA256}
}

// A reset is irrelevant to recording only when the original, durably
// published request metadata rules it out. A missing body or exchange cannot
// be used as negative evidence. This gate does not change request routing.
func (n *Netplane) verifyRecordingResetExclusions(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, prefix recordingHostPrefix) error {
	var plan *rulePlan
	for _, domain := range prefix.Domains {
		view := recordingProtocolInput(domain)
		if view == nil || !view.HTTP2 || len(view.Frames.RequestResets) == 0 {
			continue
		}
		if plan == nil {
			var err error
			plan, err = compileRequestPlan(ctx, n.ruleMemory, workspace, recording.Match)
			if err != nil {
				return err
			}
			defer plan.close()
		}
		pubs := make(map[store.NetworkRequestAdmission]store.NetworkRequestPublication, len(domain.Publications))
		for _, pub := range domain.Publications {
			pubs[pub.Admission] = pub
		}
		streams := make(map[uint32]http2LiveRequestStream, len(view.Streams))
		for _, stream := range view.Streams {
			streams[stream.StreamID] = stream
		}
		checked := map[uint32]bool{}
		for _, reset := range view.Frames.RequestResets {
			if checked[reset.StreamID] {
				continue
			}
			stream, ok := streams[reset.StreamID]
			pub, published := pubs[stream.Admission]
			if !ok || stream.RequestEndStream || !published || pub.FirstPublicationSeq <= 0 || pub.Source.BindingID != recording.BindingID || pub.Source.AttemptID != recording.AttemptID || pub.Source.Admission == nil || *pub.Source.Admission != stream.Admission {
				return errors.New("NETWORK_RECORDING_HTTP2_RESET_PUBLICATION_UNCONFIRMED")
			}
			var flow contracts.Flow
			if _, err := n.DB.GetInWorkspace(ctx, "flow", pub.Admission.FlowID, workspace, &flow); err != nil {
				return err
			}
			value, err := n.evaluateRequest(ctx, workspace, flow, plan, nil, false)
			if err != nil {
				return err
			}
			if !value.metadataNonmatch {
				return errors.New("NETWORK_RECORDING_HTTP2_MATCHING_REQUEST_RESET")
			}
			checked[reset.StreamID] = true
		}
	}
	return nil
}

// This resolves request coverage only inside the already verified window. It
// does not prove source retirement or consume any bytes/publications after stop.
func (n *Netplane) recordingSourceRequestCoverage(ctx context.Context, workspace string, binding contracts.Binding, source requestSourceGap, after, through int64, plan *rulePlan, window *recordingPrefixWindow) (handled, complete bool, refs []string, err error) {
	if window == nil || source.Reason != "transparent_http_capture_incomplete" && source.Reason != "transparent_tunnel_cancelled" {
		return
	}
	if !window.Complete || window.Start.Event.BoundarySeq != after || window.Stop.Event.BoundarySeq != through {
		err = recordingPrefixError("source coverage window")
		return
	}
	for _, domain := range window.Stop.Prefix.Domains {
		if domain.Native.ConnectionID != source.NativeConnectionID {
			continue
		}
		if scope := domain.PlanSourceScope; scope != nil && recordingPlanSourceScopeExcludesGap(*scope, source) {
			return true, true, append([]string{}, window.EvidenceRefs...), nil
		}
		if source.CaptureSourceID != source.TunnelID {
			continue
		}
		live := recordingProtocolInput(domain)
		if live == nil {
			continue
		}
		h2 := live
		protocol := "http"
		if live.Secure {
			protocol = "tls"
		}
		if p := recordingConnectInput(domain); p != nil {
			parent := source.TunnelID == p.ParentTunnelID && source.Protocol == "http" && source.ParentTunnelID == "" && source.ProtocolLayer == ""
			child := source.TunnelID == p.TunnelID && source.Protocol == protocol && source.ParentTunnelID == p.ParentTunnelID && source.ProtocolLayer == connectProtocolLayer
			if !parent && !child {
				continue
			}
		} else if source.TunnelID != domain.Cut.SourceID || source.Protocol != protocol || source.ParentTunnelID != "" || source.ProtocolLayer != "" {
			continue
		}
		// The immutable publication identifies the birth binding as well as
		// physical ingress; a current rules head cannot relabel an old gap.
		if source.BindingID != binding.BindingID || source.Generation != binding.Revision || source.CaptureID != "" && source.CaptureID != window.Stop.Prefix.Producer.CaptureID {
			continue
		}
		if len(domain.Publications) > 0 {
			birth := domain.Publications[0].Source
			if source.BindingID != birth.SourceBindingID || source.Generation != birth.SourceRulesGeneration || source.SessionID != birth.SessionID || source.DeviceID != birth.DeviceID {
				continue
			}
		} else if window.Stop.Prefix.Producer.BindingID != binding.BindingID || window.Stop.Prefix.Producer.RulesGeneration != binding.Revision {
			continue
		}
		handled = true
		// A nil matcher is the existing unfiltered request domain. Use the
		// same match-all plan as the ordinary publication coverage reader.
		if plan == nil {
			plan, err = compileRequestPlan(ctx, n.ruleMemory, workspace, contracts.NetworkRequestMatch{})
			if err != nil {
				return
			}
			defer plan.close()
		}
		ends := map[store.NetworkRequestAdmission]bool{}
		for _, stream := range h2.Streams {
			ends[stream.Admission] = stream.RequestEndStream
		}
		publications := append([]store.NetworkRequestPublication{}, domain.Publications...)
		for _, pub := range window.LatePublications {
			if pub.Admission.DomainID == h2.DomainID {
				publications = append(publications, pub)
				if stream, ok := window.LateStreams[pub.Admission]; ok {
					ends[pub.Admission] = stream.RequestEndStream
				}
			}
		}
		for _, publication := range publications {
			var flow contracts.Flow
			if _, err = n.DB.GetInWorkspace(ctx, "flow", publication.Admission.FlowID, workspace, &flow); err != nil {
				return
			}
			value, evaluateErr := n.evaluateRequest(ctx, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
			if evaluateErr != nil {
				err = evaluateErr
				return
			}
			if ended, isH2 := ends[publication.Admission]; isH2 && !ended && !value.metadataNonmatch || value.pending {
				return
			}
			refs = append(refs, value.request.EvidenceRefs...)
		}
		return true, true, append(refs, window.EvidenceRefs...), nil
	}
	return
}

func recordingPrefixError(detail string) error {
	return errors.New("NETWORK_RECORDING_PREFIX_REFERENCE_INVALID: " + detail)
}

// The returned release owns decoded evidence until the caller finishes using
// the window. All helpers below read historical DB/evidence; none arm or query
// a live native/TLS/parser owner.
func (n *Netplane) readRecordingPrefixWindow(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, knowledge, proofThrough int64) (window recordingPrefixWindow, release func(), err error) {
	releases := []func(){}
	pages := &hostCaptureReceiptPages{pool: n.captureMemory, workspace: workspace, pages: map[string]hostCaptureReceiptPage{}}
	ctx = context.WithValue(ctx, hostCaptureReceiptPagesKey{}, pages)
	release = func() {
		for _, done := range releases {
			done()
		}
		pages.close()
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	if workspace == "" || recording.WorkspaceID != workspace || recording.ThroughSeq == nil || *recording.ThroughSeq < recording.AfterSeq ||
		knowledge < *recording.ThroughSeq || proofThrough < knowledge {
		return window, release, recordingPrefixError("recording window")
	}
	var binding contracts.Binding
	if _, err = n.DB.GetInWorkspace(ctx, "binding", recording.BindingID, workspace, &binding); err != nil {
		return
	}
	if binding.BindingID != recording.BindingID || binding.AttemptID != recording.AttemptID {
		err = recordingPrefixError("binding")
		return
	}
	events, readErr := n.DB.NetworkRecordingBoundaryEvents(ctx, workspace, recording.RecordingID, proofThrough)
	if readErr != nil {
		err = readErr
		return
	}
	boundaries, released := map[string]store.NetworkRecordingBoundaryEvent{}, map[string]store.NetworkRecordingBoundaryEvent{}
	for _, event := range events {
		target := boundaries
		if event.ReleaseEvidenceID != "" {
			target = released
		}
		if _, exists := target[event.Phase]; exists {
			err = recordingPrefixError("duplicate event")
			return
		}
		target[event.Phase] = event
	}
	if len(boundaries) != 2 || len(released) != 2 {
		err = errors.New("NETWORK_RECORDING_BOUNDARY_OR_RELEASE_PROOF_MISSING")
		return
	}
	window.Complete = true
	window.KnowledgeThrough = knowledge
	recordingRefs := make(map[string]bool, len(recording.EvidenceRefs))
	for _, id := range recording.EvidenceRefs {
		recordingRefs[id] = true
	}
	for _, phase := range []string{"start", "stop"} {
		b := &window.Start
		expectedSeq := recording.AfterSeq
		if phase == "stop" {
			b, expectedSeq = &window.Stop, *recording.ThroughSeq
		}
		event, ok := boundaries[phase]
		re, releaseOK := released[phase]
		if !ok || !releaseOK || event.BoundarySeq != expectedSeq || event.CheckpointID != re.CheckpointID || re.Sequence <= event.Sequence {
			err = recordingPrefixError("boundary/release event")
			return
		}
		b.Event = event
		read := func(id, kind string, value any) error {
			if !recordingRefs[id] {
				return recordingPrefixError("unretained evidence")
			}
			done, e := n.Evidence.DecodeOwned(ctx, id, workspace, func(raw []byte, item contracts.EvidenceItem) error {
				if item.Kind != kind || item.Hash != digest.Hash(raw) || contracts.DecodeJSON(raw, value) != nil {
					return recordingPrefixError(kind)
				}
				if kind == "network_recording_input_prefix" && !recordingHTTP1InterruptFieldsPresent(raw) {
					return recordingPrefixError("TLS HTTP1 interrupt fields")
				}
				return nil
			})
			if e != nil {
				return e
			}
			releases = append(releases, done)
			window.EvidenceRefs = append(window.EvidenceRefs, id)
			return nil
		}
		if err = read(event.ProofEvidenceID, "network_recording_boundary", &b.Proof); err != nil {
			return
		}
		p := b.Proof
		if p.Contract != store.RecordingBoundaryContract || p.Phase != phase || p.CheckpointID != event.CheckpointID || p.WorkspaceID != workspace || p.RecordingID != recording.RecordingID || p.BindingID != binding.BindingID || p.AttemptID != binding.AttemptID || p.SessionID != binding.SessionID || len(p.SourceEvidenceRefs) == 0 {
			err = recordingPrefixError("boundary proof owner")
			return
		}
		if err = read(re.ReleaseEvidenceID, "network_recording_boundary_release", &b.Release); err != nil {
			return
		}
		r := b.Release
		hash, hashErr := recordingHostReceiptHash(r.Boundary)
		if hashErr != nil {
			err = hashErr
			return
		}
		if r.Contract != recordingHostPrefixContract || r.Phase != phase || r.PrefixEvidenceID == "" || r.Boundary.CheckpointID != event.CheckpointID || r.Boundary.BoundarySeq != expectedSeq || r.BoundarySHA256 != hash || !recordingBoundarySnapshotMatches(recording, r.Boundary.Recording, phase) || !slices.Contains(r.Boundary.Recording.EvidenceRefs, event.ProofEvidenceID) || !slices.Contains(p.SourceEvidenceRefs, r.PrefixEvidenceID) {
			err = recordingPrefixError("immutable boundary release receipt")
			return
		}
		if err = read(r.PrefixEvidenceID, "network_recording_input_prefix", &b.Prefix); err != nil {
			return
		}
		prefix := b.Prefix
		if prefix.Contract != recordingHostPrefixContract || prefix.Phase != phase || prefix.RecordingID != recording.RecordingID || prefix.BindingID != binding.BindingID || prefix.Producer.CheckpointID != event.CheckpointID {
			err = recordingPrefixError("input prefix owner")
			return
		}
		publications, sourceRefs := recordingHostPublications(prefix)
		sourceRefs = append(sourceRefs, r.PrefixEvidenceID)
		if !reflect.DeepEqual(publications, p.Publications) || !reflect.DeepEqual(sourceRefs, p.SourceEvidenceRefs) {
			err = recordingPrefixError("publication/reference closure")
			return
		}
		retiredRefs, retirementErr := n.verifyRecordingHostInputRetirements(ctx, workspace, binding, recording, prefix, r.RetiredInputs, re.Sequence-1)
		if retirementErr != nil {
			err = retirementErr
			return
		}
		if !verifyRecordingHTTP1ReadContinuations(prefix, r) {
			err = recordingPrefixError("HTTP/1 read continuation owner")
			return
		}
		if len(r.DrainingStopReads) != 0 && phase != "stop" {
			err = recordingPrefixError("draining read outside stop")
			return
		}
		for _, retired := range r.RetiredInputs {
			if _, exists := r.DrainingStopReads[retired.NativeConnectionID]; exists {
				err = recordingPrefixError("duplicate draining source proof")
				return
			}
		}
		for _, read := range r.DrainingStopReads {
			retiredRefs = append(retiredRefs, read.EvidenceID)
		}
		seenRefs := map[string]bool{}
		for _, id := range slices.Concat(p.SourceEvidenceRefs, r.Released.EvidenceRefs, retiredRefs) {
			if id == "" {
				err = recordingPrefixError("empty evidence reference")
				return
			}
			if seenRefs[id] {
				continue
			}
			seenRefs[id] = true
			var item contracts.EvidenceItem
			if _, err = n.DB.GetInWorkspace(ctx, "evidence", id, workspace, &item); err != nil {
				return
			}
			if item.WorkspaceID != workspace || item.Availability != "available" || !recordingRefs[id] {
				err = recordingPrefixError("source evidence availability")
				return
			}
			window.EvidenceRefs = append(window.EvidenceRefs, id)
		}
		boundaryRefs := make(map[string]bool, len(r.Boundary.Recording.EvidenceRefs))
		for _, id := range r.Boundary.Recording.EvidenceRefs {
			boundaryRefs[id] = true
		}
		for _, id := range p.SourceEvidenceRefs {
			if !boundaryRefs[id] {
				err = recordingPrefixError("boundary evidence closure")
				return
			}
		}
		positive, e := n.verifyRecordingHostProducer(ctx, workspace, binding, prefix, r, event.BoundarySeq, &window.EvidenceRefs)
		if e != nil {
			err = e
			return
		}
		if !positive {
			window.markIncomplete("host_producer:" + phase)
		}
		for _, domain := range prefix.Domains {
			positive, e = n.verifyRecordingInputDomain(ctx, workspace, binding, recording, prefix.Producer, domain, event.BoundarySeq, phase)
			if e != nil {
				err = e
				return
			}
			if !positive {
				window.markIncomplete(recordingInputDomainFailureReason(domain))
			}
		}
	}
	if window.Start.Event.Sequence >= window.Stop.Event.Sequence || window.Start.Release.Boundary.CheckpointID == window.Stop.Release.Boundary.CheckpointID || window.Start.Release.Released.Released.Sequence >= window.Stop.Prefix.Producer.Started.Sequence {
		err = recordingPrefixError("start/stop order")
		return
	}
	if err = n.resolveRecordingHTTP2Pending(ctx, workspace, recording, &window, &releases); err != nil {
		return
	}
	positive, e := n.verifyRecordingPublicationWindow(ctx, workspace, recording, window)
	if e != nil {
		err = e
		return
	}
	if !positive {
		window.markIncomplete("publication_window")
	}
	owner, e := n.recordingHistoricalHostOwner(ctx, workspace, window.Stop.Prefix.Producer)
	if e != nil {
		err = e
		return
	}
	if window.Stop.Release.Released.Released.Sequence == 0 {
		err = recordingPrefixError("stop release frontier")
		return
	}
	window.FutureBirths, err = n.recordingFutureNativeBirths(ctx, owner, window.Stop.Prefix.Producer, window.Stop.Release.Released.Released.Sequence+1, &window.EvidenceRefs)
	if err != nil {
		return
	}
	sort.Strings(window.EvidenceRefs)
	window.EvidenceRefs = slices.Compact(window.EvidenceRefs)
	return
}

func recordingBoundarySnapshotMatches(current, saved store.NetworkRecordingDocument, phase string) bool {
	if saved.WorkspaceID != current.WorkspaceID || saved.RecordingID != current.RecordingID || saved.BindingID != current.BindingID || saved.AttemptID != current.AttemptID || !reflect.DeepEqual(saved.Match, current.Match) || saved.AfterSeq != current.AfterSeq || saved.StartedAt != current.StartedAt || saved.State != "recording" || saved.Count != 0 || saved.ArchiveEvidenceID != "" || saved.ArchiveHash != "" || saved.Replay != nil {
		return false
	}
	if phase == "start" {
		return saved.ThroughSeq == nil && saved.StoppedAt == ""
	}
	return reflect.DeepEqual(saved.ThroughSeq, current.ThroughSeq) && saved.StoppedAt == current.StoppedAt && saved.StoppedAt != ""
}

func (n *Netplane) verifyRecordingPreWindowIngress(ctx context.Context, workspace string, binding contracts.Binding, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, limit int64) (bool, error) {
	invalid := recordingPrefixError("pre-window ingress")
	if domain.PreWindowIngressRetiredSeq <= 0 || domain.PreWindowIngressRetiredSeq > limit ||
		domain.Terminal == nil || domain.Native.Terminal == nil || domain.Connect != nil || domain.Live != nil ||
		domain.PlanSourceScope != nil || domain.RetiredHost != nil || domain.HeldFailedDial != nil || domain.TLSPreapplication != nil ||
		domain.WireReadError != "" || domain.HTTP1ReadInterruptWireErrors != 0 {
		return false, invalid
	}
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, domain.Native.ConnectionID, limit)
	if err != nil {
		return false, err
	}
	if record == nil || len(record.EvidenceRefs) == 0 || !recordingRefsContain(domain.EvidenceRefs, record.EvidenceRefs) {
		return false, invalid
	}
	host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
	if err != nil {
		return false, err
	}
	if host.Wire == nil || captureHash(host) != captureHash(domain.Terminal) {
		return false, invalid
	}
	native := domain.Native.Terminal
	want := inputCheckpointCut{SourceID: host.TunnelID,
		Observed: inputCheckpointPrefix{Bytes: native.ClientReadBytes, SHA256: native.ClientObservedSHA256},
		Sent:     inputCheckpointPrefix{Bytes: native.ClientSendCompletedBytes, SHA256: native.ClientSendCompletedSHA256},
		HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
	if domain.Cut != want {
		return false, invalid
	}
	for _, publication := range domain.Publications {
		if publication.FirstPublicationSeq <= 0 || publication.FirstPublicationSeq >= domain.PreWindowIngressRetiredSeq {
			return false, invalid
		}
	}
	sequence, err := n.recordingPreWindowIngress(ctx, workspace, binding, cut, domain, host, limit)
	return sequence == domain.PreWindowIngressRetiredSeq, err
}

func (n *Netplane) verifyRecordingInputDomain(ctx context.Context, workspace string, binding contracts.Binding, recording store.NetworkRecordingDocument, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, boundary int64, phase string) (bool, error) {
	d := domain.Cut
	if domain.FailedDial != nil {
		// The producer verifier joins this finite domain to the original
		// native terminal and host receipt while both are in hand.
		if domain.Terminal != nil || domain.Native.Terminal != nil || domain.Native.PreCarrier != nil || domain.Native.ReservationTerminal != nil || domain.PlanSourceScope != nil ||
			domain.Connect != nil || domain.Live != nil || domain.RetiredHost != nil || domain.HeldFailedDial != nil || domain.TLSPreapplication != nil || domain.PreWindowIngressRetiredSeq != 0 ||
			len(domain.Publications) != 0 || domain.WireReadError != "" || domain.HTTP1ReadInterruptWireErrors != 0 ||
			!validLowerSHA256(domain.FailedDialHostSHA256) || !validLowerSHA256(domain.FailedDialNativeSHA256) {
			return false, recordingPrefixError("compact failed dial domain")
		}
		return true, nil
	}
	if domain.FailedDialHostSHA256 != "" || domain.FailedDialNativeSHA256 != "" {
		return false, recordingPrefixError("unexpected failed dial receipt reference")
	}
	if domain.PreWindowIngressRetiredSeq != 0 {
		limit := boundary
		if phase == "stop" {
			limit = recording.AfterSeq
		}
		return n.verifyRecordingPreWindowIngress(ctx, workspace, binding, cut, domain, limit)
	}
	if domain.PlanSourceScope != nil {
		return n.verifyRecordingPlanSourceScope(ctx, workspace, binding, recording, cut, domain, phase)
	}
	if native := domain.Native; native.ReservationTerminal != nil {
		empty := inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}
		return verifyHostRecordingReservationTerminal(native, cut) && d == (inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: native.ConnectionID, Observed: empty, Sent: empty}) && domain.RetiredHost == nil && domain.Connect == nil && domain.Live == nil && domain.Terminal == nil && domain.FailedDial == nil && domain.HeldFailedDial == nil && domain.TLSPreapplication == nil && len(domain.Publications) == 0 && domain.WireReadError == "" && domain.HTTP1ReadInterruptWireErrors == 0, nil
	}
	if p := domain.RetiredHost; p != nil {
		if p.Contract != "network_recording_retired_host_v1" || p.Cut != d || d.CheckpointID != cut.CheckpointID || p.Host == nil || p.Host.RetiredInput == nil || domain.Connect != nil || domain.Live != nil || domain.Terminal != nil || domain.FailedDial != nil || domain.HeldFailedDial != nil || domain.TLSPreapplication != nil || domain.WireReadError != "" || domain.HTTP1ReadInterruptWireErrors != 0 {
			return false, recordingPrefixError("retired host domain owner")
		}
		record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, domain.Native.ConnectionID, boundary)
		if err != nil {
			return false, err
		}
		if record == nil || !reflect.DeepEqual(*record, p.HostReceipt) || !recordingRefsContain(domain.EvidenceRefs, record.EvidenceRefs) {
			return false, recordingPrefixError("original retired host receipt")
		}
		host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
		if err != nil {
			return false, err
		}
		if captureHash(host) != captureHash(p.Host) {
			return false, recordingPrefixError("original retired host input")
		}
		capture, owned, err := n.hostCaptureSourceForTransport(ctx, workspace, binding, nil, host.TunnelID, domain.Native.ConnectionID)
		if err != nil {
			return false, err
		}
		if !owned || capture != cut.CaptureID {
			return false, recordingPrefixError("retired host source association")
		}
		original := recordingHostInputDomain{Native: domain.Native}
		if err = attachRecordingRetiredHost(workspace, binding, cut, &original, *record, host); err != nil {
			return false, err
		}
		return original.Cut == d && reflect.DeepEqual(original.Publications, domain.Publications), nil
	}
	if native := domain.Native; native.PreCarrier != nil || native.Current != nil && native.Current.emptyInputPrefix() {
		empty := inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}
		return d == (inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: native.ConnectionID, Observed: empty, Sent: empty}) &&
			domain.Connect == nil && domain.FailedDial == nil && domain.HeldFailedDial == nil && domain.TLSPreapplication == nil && domain.Live == nil && domain.Terminal == nil && native.Terminal == nil && (native.PreCarrier == nil && native.Closed.EventID == "" || native.PreCarrier != nil && native.Current == nil && native.Closed == native.PreCarrier.Closed && native.Connected.EventID == "") &&
			len(domain.Publications) == 0 && domain.WireReadError == "" && domain.HTTP1ReadInterruptWireErrors == 0, nil
	}
	if domain.HeldFailedDial != nil {
		p := domain.HeldFailedDial
		if domain.FailedDial != nil || domain.Connect != nil || domain.Live != nil || domain.Terminal != nil || domain.TLSPreapplication != nil || d != p.Cut || len(domain.Publications) != 0 || domain.WireReadError != "" || domain.HTTP1ReadInterruptWireErrors != 0 || !recordingRefsContain(domain.EvidenceRefs, p.HostReceipt.EvidenceRefs) || p.Host == nil || p.Host.FailedDial == nil || !recordingRefsContain(domain.EvidenceRefs, p.Host.FailedDial.Initial.EvidenceRefs) || !recordingRefsContain(domain.EvidenceRefs, p.Host.FailedDial.Retirement.EvidenceRefs) {
			return false, recordingPrefixError("held failed dial domain owner")
		}
		return n.verifyRecordingHeldFailedDial(ctx, workspace, binding, cut, domain.Native, p, boundary)
	}
	if domain.Connect != nil {
		return verifyRecordingConnectDomain(workspace, binding, cut, domain)
	}
	if d.SourceID == "" || d.Observed.Bytes < 0 || !validLowerSHA256(d.Observed.SHA256) || d.Observed != d.Sent || d.Sent != d.HostWire || (domain.Live == nil) == (domain.Terminal == nil) {
		return false, recordingPrefixError("input domain")
	}
	var admissions []store.NetworkRequestAdmission
	if domain.Live != nil {
		if err := validateInputCheckpointCut(d, d.SourceID); err != nil {
			return false, err
		}
		if d.CheckpointID != cut.CheckpointID {
			return false, recordingPrefixError("live checkpoint identity")
		}
		native, live := domain.Native.Current, domain.Live
		if native == nil || domain.Native.Terminal != nil || native.ObservedOffset > math.MaxInt64 || native.SendCompletedOffset > math.MaxInt64 || d.Observed != (inputCheckpointPrefix{Bytes: int64(native.ObservedOffset), SHA256: native.ObservedSHA256}) || d.Sent != (inputCheckpointPrefix{Bytes: int64(native.SendCompletedOffset), SHA256: native.SendCompletedSHA256}) || live.DomainID != d.SourceID {
			return false, recordingPrefixError("native/live frontier")
		}
		if live.TLS != nil && live.TLS.HTTP1Interrupts != nil {
			p := live.TLS.HTTP1Interrupts
			if domain.HTTP1ReadInterruptWireErrors != int64(p.WireErrors) || domain.WireReadError != tlsHTTP1InterruptErrorText(p) {
				return false, recordingPrefixError("TLS HTTP1 wire error inventory")
			}
		}
		return verifyRecordingLiveInput(d, *live, domain.Publications, d.SourceID, domain.Native.ConnectionID, cut.CaptureID)
	} else {
		if d.CheckpointID != "" {
			return false, recordingPrefixError("terminal checkpoint identity")
		}
		if domain.Native.Terminal == nil || domain.Native.Current != nil && !domain.Native.Current.matchesTerminalRequestPrefix(domain.Native.Terminal) {
			return false, recordingPrefixError("native terminal")
		}
		record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, domain.Native.ConnectionID, boundary)
		if err != nil {
			return false, err
		}
		if record == nil || len(record.EvidenceRefs) == 0 {
			return false, errors.New("NETWORK_RECORDING_TERMINAL_HOST_RECEIPT_MISSING")
		}
		host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
		if err != nil {
			return false, err
		}
		if captureHash(host) != captureHash(domain.Terminal) || !host.MatchesBinding(workspace, binding) || host.TunnelID != d.SourceID || !recordingRefsContain(domain.EvidenceRefs, record.EvidenceRefs) {
			return false, recordingPrefixError("original terminal host")
		}
		native := domain.Native.Terminal
		if d.Observed != (inputCheckpointPrefix{Bytes: native.ClientReadBytes, SHA256: native.ClientObservedSHA256}) || d.Sent != (inputCheckpointPrefix{Bytes: native.ClientSendCompletedBytes, SHA256: native.ClientSendCompletedSHA256}) || d.HostWire != (inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}) {
			return false, recordingPrefixError("terminal B/C/W")
		}
		if domain.TLSPreapplication != nil {
			original, err := n.recordingTLSPreapplication(ctx, workspace, binding, host, native, boundary)
			if err != nil {
				return false, err
			}
			return original != nil && reflect.DeepEqual(original, domain.TLSPreapplication) &&
				recordingRefsContain(domain.EvidenceRefs, []string{original.TLSPreapplicationEvidenceRef}) && len(domain.Publications) == 0, nil
		}
		admitted, empty, confirmed := recordingTerminalRequestDomain(host, native)
		if !confirmed {
			return false, recordingPrefixError("original terminal wire")
		}
		if empty {
			return len(domain.Publications) == 0, nil
		}
		for _, publication := range domain.Publications {
			admissions = append(admissions, publication.Admission)
		}
		if int64(len(admissions)) != admitted {
			return false, nil
		}
	}
	if len(admissions) != len(domain.Publications) {
		return false, nil
	}
	for index, admission := range admissions {
		publication := domain.Publications[index]
		if admission.DomainID != d.SourceID || admission.Ordinal != uint64(index+1) || admission.FlowID == "" || admission != publication.Admission || publication.Source.NativeConnectionID != domain.Native.ConnectionID || publication.Source.TunnelID != d.SourceID || publication.Source.CaptureID != cut.CaptureID {
			return false, recordingPrefixError("domain admission/publication")
		}
	}
	return true, nil
}

// Application facts are checked in their own owner domain, after the caller
// has independently joined that domain to the physical native cut.
func verifyRecordingLiveInput(d inputCheckpointCut, live liveInputCheckpointFacts, publications []store.NetworkRequestPublication, physicalTunnelID, nativeID, captureID string) (bool, error) {
	if live.DomainID != d.SourceID || validateInputCheckpointCut(d, d.SourceID) != nil {
		return false, recordingPrefixError("application domain cut")
	}
	if live.Status != "acknowledged" || live.Reason != "" {
		return false, nil
	}
	if live.HTTP2 != nil {
		if live.TLS != nil && live.TLS.HTTP1Interrupts != nil {
			return false, nil
		}
		if !verifyHTTP2LivePrefix(d, live) {
			return false, nil
		}
		return verifyRecordingDomainAdmissions(d.SourceID, physicalTunnelID, nativeID, captureID, live.Admissions, publications)
	}
	if live.TLS != nil {
		a := live.TLS
		if !recordingTLSApplicationPrefix(a, d) || live.Plaintext != nil || live.TerminalInput != a.TerminalInput {
			return false, nil
		}
		if live.EmptyApplicationPrefix {
			if a.HTTP1Interrupts != nil {
				return false, nil
			}
			empty := !a.TerminalInput && a.Application == (inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}) && live.HTTP1 == nil && len(live.Admissions) == 0 && len(publications) == 0
			if live.HTTP2Unstarted == nil {
				return empty && a.ApplicationReader == "protocol_probe", nil
			}
			h := live.HTTP2Unstarted
			return empty && a.ApplicationReader == "http" && h.Contract == "go_http2_unstarted_preface_checkpoint_v1" && h.DomainID == d.SourceID && h.ParserReadTicket != 0 && h.ParserReadTicket == a.ParserRead && h.TLSApplicationReadTicket == a.ApplicationRead && h.TLSWireReadTicket == a.WireRead && h.ClientPrefaceUnstarted, nil
		}
		if live.HTTP2Unstarted != nil || live.HTTP1 == nil || a.Application != (inputCheckpointPrefix{Bytes: live.HTTP1.ClientBytes, SHA256: live.HTTP1.ClientSHA256}) || !a.TerminalInput && a.ApplicationReader != "http" || a.TerminalInput && a.InputEOF.ApplicationReader != "http" {
			return false, nil
		}
	} else if live.HTTP2Unstarted != nil || live.Plaintext == nil || *live.Plaintext != d.HostWire || live.TerminalInput || live.EmptyApplicationPrefix {
		return false, nil
	}
	h1, admissions := live.HTTP1, live.Admissions
	if h1 == nil || h1.Producer != "go_http1_live_request_prefix_v1" || !h1.ParserAcknowledged || !h1.RetainedComplete || !h1.RequestBoundary || h1.Error != "" || h1.ClientBytes < 0 || !validLowerSHA256(h1.ClientSHA256) || h1.ParserConsumedBytes != h1.ClientBytes || h1.ParsedRequests != h1.AdmittedRequests || h1.AdmittedRequests < 0 || h1.UpgradedRequests != 0 || !validLowerSHA256(h1.ParsedSHA256) || h1.ParsedSHA256 != h1.AcknowledgedSHA256 {
		return false, nil
	}
	if live.TLS == nil && (inputCheckpointPrefix{Bytes: h1.ClientBytes, SHA256: h1.ClientSHA256}) != d.HostWire {
		return false, recordingPrefixError("plaintext parser frontier")
	}
	if int64(len(admissions)) != h1.AdmittedRequests {
		return false, nil
	}
	if live.TLS != nil && live.TLS.HTTP1Interrupts != nil && int64(len(live.TLS.HTTP1Interrupts.Entries)) > h1.AdmittedRequests {
		return false, nil
	}
	return verifyRecordingDomainAdmissions(d.SourceID, physicalTunnelID, nativeID, captureID, admissions, publications)
}

func verifyRecordingDomainAdmissions(domainID, physicalTunnelID, nativeID, captureID string, admissions []store.NetworkRequestAdmission, publications []store.NetworkRequestPublication) (bool, error) {
	if len(admissions) != len(publications) {
		return false, nil
	}
	for index, a := range admissions {
		p := publications[index]
		if a.DomainID != domainID || a.Ordinal != uint64(index+1) || a.FlowID == "" || a != p.Admission || p.Source.Admission == nil || *p.Source.Admission != a || p.Source.NativeConnectionID != nativeID || p.Source.TunnelID != physicalTunnelID || p.Source.CaptureID != captureID {
			return false, recordingPrefixError("domain admission/publication")
		}
	}
	return true, nil
}

func verifyRecordingConnectDomain(workspace string, binding contracts.Binding, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain) (bool, error) {
	p, d, native := domain.Connect, domain.Cut, domain.Native.Current
	if p.Contract != "go_connect_composite_input_prefix_v3" || domain.Live != nil || domain.Terminal != nil || domain.TLSPreapplication != nil || domain.Native.Terminal != nil || domain.Native.PreCarrier != nil || native == nil || !p.PhysicalSource.MatchesBinding(workspace, binding) || p.PhysicalSource.NativeConnectionID != domain.Native.ConnectionID || p.PhysicalSource.TunnelID != d.SourceID || p.ParentTunnelID != d.SourceID || p.TunnelID == "" || p.TunnelID == p.ParentTunnelID || p.Authority == "" || p.Status < 200 || p.Status >= 300 || d.CheckpointID != producer.CheckpointID || validateInputCheckpointCut(d, d.SourceID) != nil || native.ObservedOffset > math.MaxInt64 || native.SendCompletedOffset > math.MaxInt64 || d.Observed != (inputCheckpointPrefix{Bytes: int64(native.ObservedOffset), SHA256: native.ObservedSHA256}) || d.Sent != (inputCheckpointPrefix{Bytes: int64(native.SendCompletedOffset), SHA256: native.SendCompletedSHA256}) {
		return false, recordingPrefixError("CONNECT physical domain")
	}
	if !verifyRecordingConnectReadPartition(p, domain) {
		return false, recordingPrefixError("CONNECT original read partition")
	}
	h, i := p.Handoff, p.Input
	if !h.OwnerTransferred || h.Error != "" || h.HeaderBytes <= 0 || h.ReadAheadBytes < 0 || h.ParentReadBytes != h.HeaderBytes+h.ReadAheadBytes || h.ParsedRequests <= 0 || !validLowerSHA256(h.HeaderSHA256) || !validLowerSHA256(h.ReadAheadSHA256) || !validLowerSHA256(h.ParsedSHA256) || h.ParsedSHA256 != h.AcknowledgedSHA256 || i.Contract != "go_connect_live_input_prefix_v2" || i.CheckpointID != producer.CheckpointID || i.ParentTunnelID != p.ParentTunnelID || i.TunnelID != p.TunnelID || i.Input.Bytes < 0 || !validLowerSHA256(i.Input.SHA256) || i.Input.Bytes < h.ReadAheadBytes || i.Combined.Bytes < h.HeaderBytes || i.Combined.Bytes-h.HeaderBytes != i.Input.Bytes || i.Combined != d.HostWire || p.Cut != (inputCheckpointCut{CheckpointID: d.CheckpointID, SourceID: p.TunnelID, Observed: i.Input, Sent: i.Input, HostWire: i.Input}) {
		return false, recordingPrefixError("CONNECT header/child prefix")
	}
	count := len(p.HeaderAdmissions)
	if int64(count) != h.ParsedRequests || count == 0 || count > len(domain.Publications) {
		return false, recordingPrefixError("CONNECT header publication count")
	}
	valid, err := verifyRecordingDomainAdmissions(p.ParentTunnelID, p.ParentTunnelID, domain.Native.ConnectionID, producer.CaptureID, p.HeaderAdmissions, domain.Publications[:count])
	if err != nil || !valid {
		return valid, err
	}
	childPublications := domain.Publications[count:]
	if p.EmptyChildWire {
		return p.Live == nil && len(childPublications) == 0 && connectCutContainsOnlyHeader(h, i, p.ReadPartition), nil
	}
	if p.Live == nil || p.Live.TerminalInput {
		return false, recordingPrefixError("CONNECT child parser checkpoint")
	}
	return verifyRecordingLiveInput(p.Cut, *p.Live, childPublications, p.ParentTunnelID, domain.Native.ConnectionID, producer.CaptureID)
}

func recordingDomainHasEmptyApplicationInput(domain recordingHostInputDomain, domainID string) bool {
	if domain.Live != nil {
		return domain.Live.DomainID == domainID && domain.Live.EmptyApplicationPrefix
	}
	if p := domain.Connect; p != nil && p.TunnelID == domainID {
		return p.EmptyChildWire || p.Live != nil && p.Live.DomainID == domainID && p.Live.EmptyApplicationPrefix
	}
	return false
}

func recordingTLSApplicationPrefix(a *tlsApplicationPrefixAck, cut inputCheckpointCut) bool {
	if a.Contract != "go_tls_application_prefix_checkpoint_v2" || a.Status != "acknowledged" || a.Reason != "" || a.CheckpointID != cut.CheckpointID || a.SourceID != cut.SourceID || a.Toolchain != tlsApplicationCheckpointToolchain || !a.HandshakeVerified || a.Wire != cut.HostWire || a.Application.Bytes < 0 || !validLowerSHA256(a.Application.SHA256) || a.OwnerError != "" {
		return false
	}
	qualified := false
	if p := a.HTTP1Interrupts; p != nil {
		if a.TerminalInput || p.DomainID != a.SourceID || a.ApplicationReader != "http" || !verifyTLSHTTP1InterruptInventory(p, a.Wire, a.Application) {
			return false
		}
		first := p.Entries[0]
		qualified = a.WireReadError == first.WireRead.Error && a.WireNonEOFError == first.WireRead.Error && a.ApplicationError == first.ApplicationRead.Error && a.ApplicationNonEOFError == first.ApplicationRead.Error &&
			tlsHTTP1InterruptsPrecedeRead(p, a.SourceID, a.Wire, a.Application, a.ParserRead, a.ApplicationRead, a.WireRead, a.RecordSequence)
		if !qualified {
			return false
		}
	}
	if !qualified && (a.WireNonEOFError != "" || a.ApplicationNonEOFError != "") {
		return false
	}
	if !a.TerminalInput {
		return a.InputEOF == nil && (qualified || a.WireReadError == "" && a.ApplicationError == "") && a.ApplicationRead != 0 && a.WireRead != 0 && a.NextHeaderDemand
	}
	eof := a.InputEOF
	return eof != nil && a.ApplicationRead == 0 && a.WireRead == 0 && !a.NextHeaderDemand && !a.Parked && a.WireReadError == io.EOF.Error() && a.ApplicationError == io.EOF.Error() && eof.WireAtRecordHeader && eof.WireRead.Ticket != 0 && eof.WireRead.Bytes == 0 && eof.WireRead.Error == io.EOF.Error() && eof.Wire == a.Wire && eof.OwnedApplicationRead != 0 && eof.ApplicationEOFObserved && eof.ApplicationRead.Ticket == eof.OwnedApplicationRead && eof.ApplicationRead.Bytes == 0 && eof.ApplicationRead.Error == io.EOF.Error() && eof.Application == a.Application && eof.WireRead == a.LastWireRead && eof.ApplicationRead == a.LastApplicationRead
}

func tlsHTTP1InterruptErrorText(p *tlsHTTP1InterruptInventory) string {
	var all []error
	for _, e := range p.Entries {
		all = append(all, errors.New(e.WireRead.Error))
	}
	if err := errors.Join(all...); err != nil {
		return err.Error()
	}
	return ""
}

func tlsHTTP1InterruptEntryFieldsPresent(raw json.RawMessage) bool {
	if !requiredJSONFields(raw, "ordinal", "parserReadTicket", "applicationRead", "wireRead", "wire", "application", "recordSequence", "atRecordHeader", "readJoined", "deadlineRestored") {
		return false
	}
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && requiredJSONFields(fields["wireRead"], "ticket", "bytes", "error") && requiredJSONFields(fields["applicationRead"], "ticket", "bytes", "error") &&
		requiredJSONFields(fields["wire"], "bytes", "sha256") && requiredJSONFields(fields["application"], "bytes", "sha256")
}

func recordingHTTP1InterruptFieldsPresent(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '{':
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return false
		}
		for key, child := range fields {
			if key == "http1Interrupts" || key == "http1TLSInterrupts" {
				if !requiredJSONFields(child, "contract", "domainId", "wireErrors", "applicationErrors", "entries") {
					return false
				}
				var p struct {
					Entries []json.RawMessage `json:"entries"`
				}
				if json.Unmarshal(child, &p) != nil {
					return false
				}
				for _, entry := range p.Entries {
					if !tlsHTTP1InterruptEntryFieldsPresent(entry) {
						return false
					}
				}
			} else if !recordingHTTP1InterruptFieldsPresent(child) {
				return false
			}
		}
	case '[':
		var children []json.RawMessage
		if json.Unmarshal(raw, &children) != nil {
			return false
		}
		for _, child := range children {
			if !recordingHTTP1InterruptFieldsPresent(child) {
				return false
			}
		}
	}
	return true
}

func recordingHTTP1TLSInterrupts(domain recordingHostInputDomain) *tlsHTTP1InterruptInventory {
	if domain.Live != nil && domain.Live.TLS != nil {
		return domain.Live.TLS.HTTP1Interrupts
	}
	host := domain.Terminal
	if domain.RetiredHost != nil {
		host = domain.RetiredHost.Host
		if host != nil && host.RetiredInput != nil && host.RetiredInput.TLS != nil && host.WireReadErrors != host.HTTP1ReadInterruptWireErrors {
			retired := host.RetiredInput.TLS
			prior := retired.HTTP1Interrupts
			if !verifyTLSRetiredInput(retired) || prior == nil || retired.ReadEnd != "deadline" || host.WireReadErrors != int64(prior.WireErrors)+1 || host.HTTP1ReadInterruptWireErrors != int64(prior.WireErrors) {
				return nil
			}
			return prior
		}
	}
	if host == nil {
		return nil
	}
	var http struct {
		Inventory *tlsHTTP1InterruptInventory `json:"http1TLSInterrupts"`
		Prefix    *http1RequestPrefixFacts    `json:"http1RequestPrefix"`
	}
	if json.Unmarshal(host.HTTPRetirement, &http) != nil || http.Prefix == nil || http.Inventory == nil || host.Protocol != "tls" || !host.TLSHandshakeComplete ||
		http.Inventory.DomainID != domain.Cut.SourceID || http.Inventory.WireErrors != uint64(host.HTTP1ReadInterruptWireErrors) || host.HTTP1ReadInterruptWireErrors != host.WireReadErrors ||
		!verifyTLSHTTP1InterruptInventory(http.Inventory, domain.Cut.HostWire, inputCheckpointPrefix{Bytes: http.Prefix.ClientBytes, SHA256: http.Prefix.ClientSHA256}) {
		return nil
	}
	return http.Inventory
}

func recordingHTTP1InterruptsContinue(before, after recordingHostInputDomain) bool {
	a := recordingHTTP1TLSInterrupts(before)
	if a == nil {
		return true
	}
	b := recordingHTTP1TLSInterrupts(after)
	return b != nil && a.Contract == b.Contract && a.DomainID == b.DomainID && len(a.Entries) <= len(b.Entries) && reflect.DeepEqual(a.Entries, b.Entries[:len(a.Entries)])
}

func verifyRecordingHTTP1ReadContinuations(prefix recordingHostPrefix, release recordingHostBoundaryRelease) bool {
	if len(release.HTTP1Reads) == 0 {
		return true
	}
	domains := make(map[string]recordingHostInputDomain, len(prefix.Domains))
	for _, d := range prefix.Domains {
		domains[d.Native.ConnectionID] = d
	}
	for _, retired := range release.RetiredInputs {
		delete(domains, retired.NativeConnectionID)
	}
	for _, proof := range release.HTTP1Reads {
		d, ok := domains[proof.NativeID]
		if !ok || len(recordingHTTP1ContinuationEntries(d, proof)) == 0 {
			return false
		}
		delete(domains, proof.NativeID)
	}
	return true
}

func recordingRefsContain(refs, required []string) bool {
	for _, ref := range required {
		if ref == "" || !slices.Contains(refs, ref) {
			return false
		}
	}
	return true
}

// A capture record may already describe a later add operation. Its retained
// descriptor proves membership only; the successful original control supplies
// the historical configuration used by the pure journal/receipt validators.
func (n *Netplane) recordingHistoricalHostOwner(ctx context.Context, workspace string, cut hostCaptureCheckpointReceipt) (hostCaptureReadOwner, error) {
	var zero hostCaptureReadOwner
	invalid := errors.New("NETWORK_RECORDING_HISTORICAL_SOURCE_REFERENCE_INVALID")
	var current struct {
		ID, WorkspaceID    string
		ConfigureHistory   []iossimcapture.ConfigureOperation
		ConfigureOperation *iossimcapture.ConfigureOperation
	}
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture", cut.CaptureID, workspace, &current); err != nil {
		return zero, err
	}
	if current.ID != cut.CaptureID || current.WorkspaceID != workspace || cut.WorkspaceID != workspace {
		return zero, invalid
	}
	original := append([]iossimcapture.ConfigureOperation{}, current.ConfigureHistory...)
	if current.ConfigureOperation != nil {
		original = append(original, *current.ConfigureOperation)
	}
	found := 0
	for _, operation := range original {
		if operation.ID == cut.SourceOperationID {
			found++
			if captureHash(operation) != captureHash(cut.SourceOperation) {
				return zero, invalid
			}
		}
	}
	source := cut.SourceOperation
	if found != 1 || source.ID == "" || source.Action != "add" || source.Process == nil || source.SessionID != cut.SessionID || source.CaptureID != cut.CaptureID || source.Generation != cut.Generation || source.BuildIdentity != cut.BuildIdentity ||
		source.Registry.RegistryID != cut.Registry.RegistryID || source.Registry.RegistryEpoch != cut.Registry.RegistryEpoch || source.Registry.ProviderEpoch != "" && source.Registry.ProviderEpoch != cut.Registry.ProviderEpoch || source.Registry.RegistryRevision > cut.Registry.RegistryRevision {
		return zero, invalid
	}
	var begin hostCaptureCheckpointControlReceipt
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", cut.SourceCursorID+":"+cut.CheckpointID+":checkpoint-begin", workspace, &begin); err != nil {
		return zero, err
	}
	if begin.Outcome != "completed" || begin.Result == nil || captureHash(begin) != captureHash(cut.Begin) {
		return zero, errors.New("NETWORK_RECORDING_HISTORICAL_CONFIGURATION_UNCONFIRMED")
	}
	configuration := begin.Result.Configuration
	identity := begin.Request.ConfigurationHash
	if configuration.SessionID != cut.SessionID || configuration.CaptureID != cut.CaptureID || configuration.Generation != cut.Generation || !validLowerSHA256(identity) || identity != begin.Result.ConfigurationHash || identity != cut.CurrentStatus.ConfigurationHash ||
		captureHash(configuration) != captureHash(cut.CurrentStatus.Configuration) {
		return zero, errors.New("NETWORK_RECORDING_HISTORICAL_CONFIGURATION_UNCONFIRMED")
	}
	r := hostCaptureReadOwner{ID: cut.CaptureID, WorkspaceID: workspace, SessionID: cut.SessionID, DeviceID: cut.DeviceID,
		Configuration: configuration, ConfigurationHash: identity, Registry: cut.Registry, BuildIdentity: cut.BuildIdentity, SourceOperationID: cut.SourceOperationID}
	if cut.SourceCursorID != r.cursorID() {
		return zero, invalid
	}
	var cursor hostCaptureSourceCursor
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", cut.SourceCursorID, workspace, &cursor); err != nil {
		return zero, err
	}
	if cursor.SessionID != r.SessionID || cursor.CaptureID != r.ID || cursor.Generation != configuration.Generation || cursor.JournalID != cut.JournalID || cursor.BuildIdentity != cut.BuildIdentity {
		return zero, invalid
	}
	r.SourceCursor, r.LostEvents = &cursor, cursor.LostEvents
	// The original add descriptor is checked byte-for-byte above. Its opaque
	// request hash cannot be recreated from the deliberately public config.
	// Bind the original successful control's configuration hash to the actual
	// first native journal row under this independently stored source cursor.
	if !validLowerSHA256(source.ConfigurationHash) || len(cursor.SourcePages) == 0 || cursor.SourcePages[0].First != 1 {
		return zero, errors.New("NETWORK_RECORDING_HISTORICAL_CONFIGURATION_UNCONFIRMED")
	}
	page := cursor.SourcePages[0]
	eventID := fmt.Sprintf("%s:%s:%s:1", r.ID, r.Configuration.Generation, cursor.JournalID)
	started, item, err := n.loadHostCaptureSourceEvent(ctx, workspace, r, cursor.JournalID, 1, eventID, page.EvidenceID)
	if err != nil {
		return zero, err
	}
	if started.Data["event"] != "source_started" || started.Data["checkpointContract"] != iossimcapture.CheckpointContract || item.Hash != page.SHA256 || !slices.Contains(cut.EvidenceRefs, page.EvidenceID) {
		return zero, errors.New("NETWORK_RECORDING_HISTORICAL_CONFIGURATION_UNCONFIRMED")
	}
	if err := validateHostCaptureCheckpointControl(r, begin); err != nil {
		return zero, err
	}
	return r, nil
}

// Historical verification uses stored operation results and raw journal rows.
// It neither observes today's held state nor invokes a component/IPC helper.
func (n *Netplane) verifyRecordingHostProducer(ctx context.Context, workspace string, binding contracts.Binding, prefix recordingHostPrefix, release recordingHostBoundaryRelease, boundary int64, evidenceRefs *[]string) (bool, error) {
	cut, resumed := prefix.Producer, release.Released
	invalid := errors.New("NETWORK_RECORDING_NATIVE_PREFIX_REFERENCE_INVALID")
	r, err := n.recordingHistoricalHostOwner(ctx, workspace, cut)
	if err != nil {
		return false, err
	}
	cursor := *r.SourceCursor
	if cut.WorkspaceID != workspace || cut.WorkspaceID != r.WorkspaceID || cut.CaptureID != r.ID || cut.SessionID != binding.SessionID || cut.SessionID != r.SessionID || cut.DeviceID != binding.DeviceID || cut.DeviceID != r.DeviceID || cut.Generation != r.Configuration.Generation || cut.SourceOperationID != r.SourceOperationID || cut.SourceCursorID != r.cursorID() || cut.JournalID == "" || cut.JournalID != cursor.JournalID || cursor.SessionID != r.SessionID || cursor.CaptureID != r.ID || cursor.Generation != cut.Generation || cut.BuildIdentity != r.BuildIdentity || cursor.BuildIdentity != cut.BuildIdentity || (cut.Registry.RegistryID != r.Registry.RegistryID || cut.Registry.RegistryEpoch != r.Registry.RegistryEpoch || cut.Registry.ProviderEpoch != r.Registry.ProviderEpoch || cut.Registry.RegistryRevision > r.Registry.RegistryRevision) || cursor.After < cut.SealSequence || cut.CutEpoch == 0 || cut.NextEpoch != cut.CutEpoch+1 || cut.MarkerOrdinal == 0 || cut.HistoryThrough+1 != cut.Started.Sequence || cut.Started.Sequence >= cut.SealSequence || cut.Sealed.Sequence != cut.SealSequence || cut.ReleaseState != "held" || cut.Released.EventID != "" || len(cut.SourceReleases) != 0 || cut.HostCommitReceiptSHA256 != "" {
		return false, invalid
	}
	birth, err := n.hostCaptureBirthBinding(ctx, r)
	if err != nil {
		return false, err
	}
	if birth.BindingID != cut.BindingID || birth.Revision != cut.RulesGeneration {
		return false, invalid
	}
	registryFollows := func(previous, current iossimcapture.RegistryIdentity) bool {
		return current.RegistryID == previous.RegistryID && current.RegistryEpoch == previous.RegistryEpoch && current.ProviderEpoch == previous.ProviderEpoch && current.RegistryRevision >= previous.RegistryRevision
	}
	var releaseRegistry iossimcapture.RegistryIdentity
	for _, action := range []string{"checkpoint-begin", "checkpoint-release"} {
		var control hostCaptureCheckpointControlReceipt
		if _, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", r.cursorID()+":"+cut.CheckpointID+":"+action, r.WorkspaceID, &control); err != nil {
			return false, err
		}
		if err = validateHostCaptureCheckpointControl(r, control); err != nil {
			return false, err
		}
		if control.Outcome != "completed" || control.Request.Action != action || control.Request.Checkpoint.CheckpointID != cut.CheckpointID {
			return false, invalid
		}
		if action == "checkpoint-begin" {
			if captureHash(control) != captureHash(cut.Begin) || control.Result.Checkpoint.CutEpoch != cut.CutEpoch || control.Result.Checkpoint.NextEpoch != cut.NextEpoch || control.Result.Checkpoint.MarkerOrdinal != cut.MarkerOrdinal || control.Result.Checkpoint.DeadlineMonotonicNanos != cut.DeadlineMonotonicNanos {
				return false, invalid
			}
		} else {
			expected := control.Request.Checkpoint.Expected
			if expected == nil || expected.CutEpoch != cut.CutEpoch || expected.RosterSHA256 != cut.RosterSHA256 || expected.ProducerReceiptSHA256 != cut.ProducerReceiptSHA256 || control.Request.Checkpoint.HostCommitReceiptSHA256 != release.BoundarySHA256 || !recordingCheckpointStatusMatches(cut, control.Result.Checkpoint, "released", release.BoundarySHA256) {
				return false, invalid
			}
			if control.Request.Registry != cut.Registry || control.Operation.Registry != cut.Registry || !registryFollows(cut.Registry, cut.CurrentStatus.Registry) || !registryFollows(cut.CurrentStatus.Registry, control.Result.Registry) {
				return false, invalid
			}
			releaseRegistry = control.Result.Registry
		}
	}
	if err = hostCaptureReadStatusOwner(r, cut.CurrentStatus); err != nil {
		return false, err
	}
	if err = hostCaptureReadStatusOwner(r, resumed.CurrentStatus); err != nil {
		return false, err
	}
	if !recordingCheckpointStatusMatches(cut, cut.CurrentStatus.Checkpoint, "held", "") || !recordingCheckpointStatusMatches(cut, resumed.CurrentStatus.Checkpoint, "released", release.BoundarySHA256) || resumed.ReleaseState != "released" || resumed.HostCommitReceiptSHA256 != release.BoundarySHA256 {
		return false, invalid
	}
	if resumed.Registry != releaseRegistry || !registryFollows(releaseRegistry, resumed.CurrentStatus.Registry) {
		return false, invalid
	}
	immutable := resumed
	immutable.ReleaseState, immutable.HostCommitReceiptSHA256 = cut.ReleaseState, cut.HostCommitReceiptSHA256
	immutable.Released, immutable.SourceReleases, immutable.EvidenceRefs, immutable.CurrentStatus = cut.Released, cut.SourceReleases, cut.EvidenceRefs, cut.CurrentStatus
	// The original successful release result witnesses this observation. Its
	// membership revision may advance while the source checkpoint stays fixed.
	immutable.Registry.RegistryRevision = cut.Registry.RegistryRevision
	if captureHash(immutable) != captureHash(cut) {
		return false, invalid
	}
	refs, ok := cursor.Checkpoints[cut.CheckpointID]
	if !ok || refs.Started != cut.Started || refs.Sealed != cut.Sealed || refs.Released != resumed.Released || !reflect.DeepEqual(refs.SourceReleases, resumed.SourceReleases) || len(refs.Roster) != len(cut.Sources) || len(refs.Sources) != len(cut.Sources) {
		return false, invalid
	}
	started, err := n.loadHostCaptureCheckpointEvent(ctx, r, cut.Started, cut.CheckpointID, "checkpoint_started")
	if err != nil {
		return false, err
	}
	sealed, err := n.loadHostCaptureCheckpointEvent(ctx, r, cut.Sealed, cut.CheckpointID, "checkpoint_sealed")
	if err != nil {
		return false, err
	}
	for key, expected := range map[string]uint64{"cutEpoch": cut.CutEpoch, "nextEpoch": cut.NextEpoch, "markerOrdinal": cut.MarkerOrdinal, "journalHistoryThrough": cut.HistoryThrough, "deadlineMonotonicNanos": cut.DeadlineMonotonicNanos} {
		for _, event := range []iossimcapture.Event{started, sealed} {
			value, e := nativeCheckpointUint(event, key)
			if e != nil || value != expected {
				return false, invalid
			}
		}
	}
	count, err := nativeCheckpointUint(sealed, "sourceCount")
	if err != nil || count != uint64(len(cut.Sources)) {
		return false, invalid
	}
	budgetBytes, err := json.Marshal(started.Data["budgets"])
	if err != nil {
		return false, err
	}
	var actualBudgets iossimcapture.CheckpointBudgets
	if contracts.DecodeJSON(budgetBytes, &actualBudgets) != nil || cut.Begin.Request.Checkpoint.Budgets == nil || actualBudgets != *cut.Begin.Request.Checkpoint.Budgets {
		return false, invalid
	}
	markers, settled := append([]hostCaptureTCPEventRef{}, refs.Roster...), append([]hostCaptureTCPEventRef{}, refs.Sources...)
	sort.Slice(markers, func(i, j int) bool { return markers[i].Sequence < markers[j].Sequence })
	sort.Slice(settled, func(i, j int) bool { return settled[i].Sequence < settled[j].Sequence })
	roster := map[string]hostCaptureCheckpointSource{}
	reservations := map[string]bool{}
	descriptors := []map[string]any{}
	var previous uint64
	for index, expected := range cut.Sources {
		actual, descriptor, e := n.decodeHostCaptureCheckpointSource(ctx, r, cut.CheckpointID, cut.CutEpoch, cut.MarkerOrdinal, markers[index], settled[index], uint64(index))
		if e != nil {
			return false, e
		}
		if actual != expected || actual.Marker.Sequence <= cut.Started.Sequence || actual.Marker.Sequence >= actual.Settled.Sequence || actual.Settled.Sequence >= cut.SealSequence || !actual.selectionAtCut(cut.HistoryThrough) || actual.AdmissionOrdinal <= previous || reservations[actual.ReservationID] {
			return false, invalid
		}
		if _, duplicate := roster[actual.ConnectionID]; duplicate {
			return false, invalid
		}
		roster[actual.ConnectionID], reservations[actual.ReservationID], previous = actual, true, actual.AdmissionOrdinal
		descriptors = append(descriptors, descriptor)
	}
	raw, err := checkpointCanonical(descriptors)
	if err != nil {
		return false, err
	}
	if digest.Hash(raw) != cut.RosterSHA256 || sealed.Data["rosterSha256"] != cut.RosterSHA256 {
		return false, invalid
	}
	seal := map[string]any{}
	for _, key := range []string{"checkpointContract", "checkpointID", "cutEpoch", "nextEpoch", "markerOrdinal", "rosterSha256", "sourceCount", "journalHistoryThrough", "deadlineMonotonicNanos"} {
		value, exists := sealed.Data[key]
		if !exists {
			return false, invalid
		}
		seal[key] = value
	}
	raw, err = checkpointCanonical(seal)
	if err != nil {
		return false, err
	}
	if digest.Hash(raw) != cut.ProducerReceiptSHA256 || sealed.Data["producerReceiptSha256"] != cut.ProducerReceiptSHA256 {
		return false, invalid
	}
	releasedSources := map[string]bool{}
	drainingDomains := map[string]recordingHostInputDomain{}
	for _, domain := range prefix.Domains {
		if _, exists := release.DrainingStopReads[domain.Native.ConnectionID]; exists {
			drainingDomains[domain.Native.ConnectionID] = domain
		}
	}
	verifiedDraining := 0
	releaseScopeComplete := true
	var futureBirths map[string]iossimcapture.Event
	seenFutureReleases := map[string]bool{}
	for _, ref := range resumed.SourceReleases {
		event, e := n.loadHostCaptureCheckpointEvent(ctx, r, ref, cut.CheckpointID, "checkpoint_source_released")
		if e != nil {
			return false, e
		}
		id, _ := event.Data["connectionID"].(string)
		disposition, _ := event.Data["disposition"].(string)
		if ref.Sequence <= cut.SealSequence || ref.Sequence >= resumed.Released.Sequence {
			return false, invalid
		}
		if _, exists := roster[id]; exists {
			if releasedSources[id] || (disposition != "handed_to_pump" && disposition != "read_resumed" && disposition != "original_operation_continues" && disposition != "already_terminal") {
				return false, invalid
			}
			closed := cursor.TCPConnections[id].Closed
			if closed.EventID != "" && closed.Sequence <= cut.SealSequence && disposition != "already_terminal" {
				return false, invalid
			}
			if disposition == "already_terminal" {
				if err = n.verifyHostCaptureCheckpointRequestTerminal(ctx, r, birth, cut, id, ref.Sequence); err != nil {
					return false, err
				}
			}
			if source := roster[id]; source.pendingFirstReadPrefix() {
				if err = n.verifyHostRecordingFirstReadRelease(ctx, r, cut, source, ref, event); err != nil {
					return false, err
				}
			}
			if expected, exists := release.DrainingStopReads[id]; exists {
				domain, found := drainingDomains[id]
				if !found || domain.Native.Current == nil || *domain.Native.Current != roster[id] {
					return false, invalid
				}
				read, err := n.recordingDrainingStopRead(ctx, r, cut, resumed, domain, ref, event)
				if err != nil {
					return false, err
				}
				if read.EventID == "" || expected != read {
					return false, invalid
				}
				verifiedDraining++
			}
			releasedSources[id] = true
			continue
		}
		// Release also revokes gates for sources admitted in the next epoch.
		// Their original reservation, rather than a UUID conversion or count,
		// establishes that they cannot carry this cut's request prefix.
		if futureBirths == nil {
			futureBirths, err = n.recordingFutureNativeBirths(ctx, r, cut, resumed.Released.Sequence, evidenceRefs)
			if err != nil {
				return false, err
			}
		}
		reservation, _ := event.Data["reservationID"].(string)
		key := "connection:" + id
		if id == "" {
			key = "reservation:" + reservation
		}
		birthEvent, exists := futureBirths[key]
		birthFacts, birthErr := hostRecordingBirth(birthEvent)
		allowed := disposition == "handed_to_pump" || disposition == "read_resumed" || disposition == "original_operation_continues" || disposition == "already_terminal"
		if id == "" {
			allowed = reservation != "" && disposition == "pending_identity_continues"
		}
		if !exists || birthErr != nil || birthEvent.Sequence >= ref.Sequence || !allowed || seenFutureReleases[birthFacts.reservation] || reservation != "" && reservation != birthFacts.reservation {
			releaseScopeComplete = false
			continue
		}
		if disposition == "already_terminal" {
			if err = n.verifyHostCaptureNextEpochOpenFailure(ctx, r, cut, id, ref.Sequence); err != nil {
				return false, err
			}
		}
		seenFutureReleases[birthFacts.reservation] = true
	}
	if len(releasedSources) != len(roster) || resumed.Released.Sequence <= cut.SealSequence || verifiedDraining != len(release.DrainingStopReads) {
		return false, invalid
	}
	releasedEvent, err := n.loadHostCaptureCheckpointEvent(ctx, r, resumed.Released, cut.CheckpointID, "checkpoint_released")
	if err != nil {
		return false, err
	}
	raw, err = json.Marshal(releasedEvent.Data["checkpoint"])
	if err != nil {
		return false, err
	}
	var releaseStatus iossimcapture.CheckpointStatus
	if contracts.DecodeJSON(raw, &releaseStatus) != nil || releaseStatus.JournalThrough != resumed.Released.Sequence || releaseStatus.JournalThrough > resumed.CurrentStatus.Checkpoint.JournalThrough || !recordingCheckpointStatusMatches(cut, &releaseStatus, "released", release.BoundarySHA256) || !sameHostCaptureCheckpointStatus(releaseStatus, *resumed.CurrentStatus.Checkpoint) {
		return false, invalid
	}
	historical := cut
	historical.EvidenceRefs = append([]string{}, cut.EvidenceRefs...)
	if err = n.verifyHostCaptureCheckpointHistory(ctx, r, &historical); err != nil {
		return false, err
	}
	*evidenceRefs = append(*evidenceRefs, historical.EvidenceRefs...)
	if !recordingRefsContain(cut.EvidenceRefs, historical.EvidenceRefs) {
		return false, invalid
	}
	// A current unscoped loss is never reinterpreted as post-cut input.
	if r.LostEvents || cursor.LostEvents {
		return false, nil
	}
	history := n.recordingNativeHistory(ctx, workspace)
	defer history.close()
	selected, preCarrier, reservationTerminals, err := n.hostRecordingNativeSelected(ctx, r, cut, &history)
	if err != nil {
		return false, err
	}
	domains := map[string]recordingHostInputDomain{}
	for _, domain := range prefix.Domains {
		id := domain.Native.ConnectionID
		if _, exists := domains[id]; exists {
			return false, invalid
		}
		domains[id] = domain
	}
	seen := 0
	for id, original := range selected {
		birthFacts, e := hostRecordingBirth(original.selected)
		if e != nil {
			return false, e
		}
		if birthFacts.epoch >= cut.NextEpoch && birthFacts.ordinal > cut.MarkerOrdinal {
			continue
		}
		domain, exists := domains[id]
		native := domain.Native
		if !exists || native.ReservationTerminal != nil || birthFacts.epoch > cut.CutEpoch || birthFacts.ordinal >= cut.MarkerOrdinal || native.ReservationID != birthFacts.reservation || native.SourceEpoch != birthFacts.epoch || native.AdmissionOrdinal != birthFacts.ordinal {
			return false, invalid
		}
		indexed := cursor.TCPConnections[id]
		localRefs := []string{native.Selected.EvidenceID}
		if native.Connected.EvidenceID != "" {
			localRefs = append(localRefs, native.Connected.EvidenceID)
		}
		if native.Closed.EvidenceID != "" {
			localRefs = append(localRefs, native.Closed.EvidenceID)
		}
		if native.Current != nil {
			localRefs = append(localRefs, native.Current.Marker.EvidenceID, native.Current.Settled.EvidenceID)
		}
		zeroInput := native.Current != nil && native.Current.emptyInputPrefix()
		if native.Selected != indexed.Selected || native.Connected != indexed.Connected && (!zeroInput || indexed.Connected.Sequence <= resumed.Released.Sequence) || !recordingRefsContain(native.EvidenceRefs, localRefs) {
			return false, invalid
		}
		var terminal *hostCaptureTCPTerminal
		if current, held := roster[id]; held {
			if native.PreCarrier != nil || native.Current == nil || *native.Current != current {
				return false, invalid
			}
			if native.Terminal != nil || domain.FailedDial != nil {
				terminal, e = n.hostCaptureCheckpointRequestTerminal(ctx, r, birth, current)
				if e != nil {
					return false, e
				}
				if native.Closed != indexed.Closed || domain.FailedDial == nil && !reflect.DeepEqual(terminal, native.Terminal) {
					return false, invalid
				}
			} else if native.Closed.EventID != "" || indexed.Closed.EventID != "" && indexed.Closed.Sequence <= cut.SealSequence {
				return false, invalid
			}
		} else if beforeCarrier := preCarrier[id]; beforeCarrier != nil {
			if native.Current != nil || native.Terminal != nil || native.Connected.EventID != "" || native.Closed != indexed.Closed || native.Selected != beforeCarrier.Selected || native.Closed != beforeCarrier.Closed || beforeCarrier.Closed.Sequence > cut.HistoryThrough || !reflect.DeepEqual(native.PreCarrier, beforeCarrier) || !recordingRefsContain(native.EvidenceRefs, beforeCarrier.evidenceRefs()) {
				return false, invalid
			}
		} else {
			if native.PreCarrier != nil || native.Current != nil || native.Terminal == nil && domain.FailedDial == nil || native.Closed != indexed.Closed || native.Connected.EventID == "" || native.Closed.EventID == "" || native.Selected.Sequence >= native.Connected.Sequence || native.Connected.Sequence >= native.Closed.Sequence || native.Closed.Sequence > cut.HistoryThrough {
				return false, invalid
			}
			terminal, e = decodeHostCaptureTCPTerminal(r, cursor, birth, id, original.selected, original.connected, original.closed)
			if e != nil {
				return false, e
			}
			if domain.FailedDial == nil && !reflect.DeepEqual(terminal, native.Terminal) || !terminal.CallbacksJoined {
				return false, invalid
			}
		}
		if domain.FailedDial != nil {
			if terminal == nil || captureHash(terminal) != domain.FailedDialNativeSHA256 {
				return false, invalid
			}
			if err := n.verifyRecordingFailedDialReference(ctx, workspace, binding, cut, domain, terminal, boundary); err != nil {
				return false, err
			}
		}
		seen++
	}
	for id, proof := range reservationTerminals {
		domain, exists := domains[id]
		if !exists || !reflect.DeepEqual(proof, domain.Native.ReservationTerminal) || !verifyHostRecordingReservationTerminal(domain.Native, cut) || !recordingRefsContain(domain.Native.EvidenceRefs, []string{proof.Reserved.EvidenceID, proof.Settled.EvidenceID}) {
			return false, invalid
		}
		seen++
	}
	return seen == len(domains) && releaseScopeComplete, nil
}

func recordingCheckpointStatusMatches(cut hostCaptureCheckpointReceipt, status *iossimcapture.CheckpointStatus, state, commit string) bool {
	return status != nil && status.Contract == iossimcapture.CheckpointContract && status.CheckpointID == cut.CheckpointID && status.CheckpointState == "producer_ready" && status.ReleaseState == state && status.CutEpoch == cut.CutEpoch && status.NextEpoch == cut.NextEpoch && status.MarkerOrdinal == cut.MarkerOrdinal && status.SealSequence == cut.SealSequence && status.DeadlineMonotonicNanos == cut.DeadlineMonotonicNanos && status.SourceCount == uint64(len(cut.Sources)) && status.RosterSHA256 == cut.RosterSHA256 && status.ProducerReceiptSHA256 == cut.ProducerReceiptSHA256 && status.HostCommitReceiptSHA256 == commit
}

// Inventory compares immutable initial publication IDs, independently of the
// matcher and of the responses which continue through their existing owners.
func (n *Netplane) verifyRecordingPublicationWindow(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, window recordingPrefixWindow) (bool, error) {
	actual, err := n.DB.NetworkFlowFirstPublications(ctx, workspace, recording.BindingID, window.KnowledgeThrough)
	if err != nil {
		return false, err
	}
	scopedPublications, err := n.verifyRecordingPlanSourceScopePublications(ctx, workspace, recording, window, actual)
	if err != nil {
		return false, err
	}
	sequences := map[string]int64{}
	for _, publication := range actual {
		sequences[publication.FlowID] = publication.Sequence
	}
	sets := []map[string]store.NetworkRequestPublication{{}, {}}
	for index, boundary := range []recordingPrefixBoundary{window.Start, window.Stop} {
		domains := map[string]recordingHostInputDomain{}
		for _, domain := range boundary.Prefix.Domains {
			domains[domain.Native.ConnectionID] = domain
		}
		for _, publication := range boundary.Proof.Publications {
			a, source := publication.Admission, publication.Source
			if a.FlowID == "" || a.DomainID == "" || a.Ordinal == 0 || source.Admission == nil || *source.Admission != a || source.FlowID != a.FlowID {
				return false, recordingPrefixError("original publication admission")
			}
			if source.BindingID != recording.BindingID {
				return false, nil
			}
			if source.WorkspaceID != workspace || source.AttemptID != recording.AttemptID || publication.FirstPublicationSeq <= 0 || publication.FirstPublicationSeq > boundary.Event.BoundarySeq {
				return false, recordingPrefixError("original publication owner/sequence")
			}
			if _, duplicate := sets[index][a.FlowID]; duplicate {
				return false, recordingPrefixError("duplicate publication")
			}
			original, e := n.DB.GetNetworkFlowSource(ctx, workspace, a.FlowID)
			if e != nil {
				return false, e
			}
			if !reflect.DeepEqual(original, source) || sequences[a.FlowID] != publication.FirstPublicationSeq {
				return false, recordingPrefixError("original NFS/first publication")
			}
			// The composite prefix binds protocol admissions to their physical
			// ingress. NFS keeps that original root even for child HTTP requests.
			domain, exists := domains[source.NativeConnectionID]
			if !exists || !recordingDomainOwnsTunnel(domain, a.DomainID) || source.TunnelID != domain.Cut.SourceID {
				return false, recordingPrefixError("publication physical/protocol domain")
			}
			var flow contracts.Flow
			if _, e = n.DB.GetInWorkspace(ctx, "flow", a.FlowID, workspace, &flow); e != nil {
				return false, e
			}
			if flow.TransportFacts == nil || flow.TransportFacts.TunnelID != a.DomainID || flow.TransportFacts.NativeConnectionID != source.NativeConnectionID {
				return false, recordingPrefixError("publication protocol source")
			}
			var birth contracts.Binding
			if _, e = n.DB.GetInWorkspace(ctx, "binding", source.SourceBindingID, workspace, &birth); e != nil {
				return false, e
			}
			linked, e := n.verifyFlowSource(ctx, workspace, flow, birth, domain.Cut.SourceID, source.NativeConnectionID)
			if e != nil {
				return false, e
			}
			captureID, hostRoot, e := n.hostCaptureSourceForTransport(ctx, workspace, birth, nil, domain.Cut.SourceID, source.NativeConnectionID)
			if e != nil {
				return false, e
			}
			if !linked || source.SourceKind != store.NetworkSourceIngress || !hostRoot || captureID != boundary.Prefix.Producer.CaptureID || source.SourceGeneration != boundary.Prefix.Producer.Generation || flow.SessionID != source.SessionID || flow.DeviceID != source.DeviceID || flow.Generation != source.RulesGeneration {
				return false, recordingPrefixError("publication source association")
			}
			sets[index][a.FlowID] = publication
		}
		for _, publication := range scopedPublications {
			if publication.FirstPublicationSeq > boundary.Event.BoundarySeq {
				continue
			}
			id := publication.Admission.FlowID
			if existing, exists := sets[index][id]; exists {
				if !reflect.DeepEqual(existing, publication) {
					return false, recordingPrefixError("scoped publication changed")
				}
				continue
			}
			sets[index][id] = publication
		}
		// Cumulative domain prefixes also account for publications preceding
		// AfterSeq. They are parser dependencies, even when outside membership.
		for id, sequence := range sequences {
			if sequence > boundary.Event.BoundarySeq {
				continue
			}
			source, e := n.DB.GetNetworkFlowSource(ctx, workspace, id)
			if errors.Is(e, store.ErrNotFound) {
				return false, nil
			}
			if e != nil {
				return false, e
			}
			if source.CaptureID != boundary.Prefix.Producer.CaptureID {
				continue
			}
			domain, exists := domains[source.NativeConnectionID]
			if !exists || source.TunnelID != domain.Cut.SourceID {
				return false, nil
			}
			if _, exists = sets[index][id]; !exists {
				return false, nil
			}
		}
		if err := n.verifyRecordingResetExclusions(ctx, workspace, recording, boundary.Prefix); err != nil {
			return false, err
		}
	}
	for _, publication := range window.LatePublications {
		sets[1][publication.Admission.FlowID] = publication
	}
	for id, publication := range sets[0] {
		if later, exists := sets[1][id]; !exists || !reflect.DeepEqual(publication, later) {
			return false, recordingPrefixError("start admission changed or absent at stop")
		}
	}
	start, stop := window.Start.Prefix, window.Stop.Prefix
	if start.Producer.CaptureID != stop.Producer.CaptureID || start.Producer.Generation != stop.Producer.Generation || start.Producer.SourceOperationID != stop.Producer.SourceOperationID || start.Producer.JournalID != stop.Producer.JournalID || (start.Producer.Registry.RegistryID != stop.Producer.Registry.RegistryID || start.Producer.Registry.RegistryEpoch != stop.Producer.Registry.RegistryEpoch || start.Producer.Registry.ProviderEpoch != stop.Producer.Registry.ProviderEpoch || start.Producer.Registry.RegistryRevision > stop.Producer.Registry.RegistryRevision) || start.Producer.BuildIdentity != stop.Producer.BuildIdentity {
		return false, recordingPrefixError("source generation changed")
	}
	if start.Producer.CutEpoch >= stop.Producer.CutEpoch || start.Producer.MarkerOrdinal >= stop.Producer.MarkerOrdinal {
		return false, recordingPrefixError("source cut order")
	}
	domains := map[string]recordingHostInputDomain{}
	for _, d := range stop.Domains {
		domains[d.Native.ConnectionID] = d
	}
	startReads := make(map[string]recordingHTTP1ReadContinuation, len(window.Start.Release.HTTP1Reads))
	for _, proof := range window.Start.Release.HTTP1Reads {
		startReads[proof.NativeID] = proof
	}
	for _, old := range start.Domains {
		later, exists := domains[old.Native.ConnectionID]
		// An unissued or pending-first-read source gains its first host domain
		// only after start release. Both boundary readers prove that same birth;
		// the empty start prefix supplies no later publications or wire facts.
		emptyAtStart := old.Native.Current != nil && old.Native.Current.emptyInputPrefix()
		if !exists || old.Native.ReservationID != later.Native.ReservationID || old.Native.SourceEpoch != later.Native.SourceEpoch || old.Native.AdmissionOrdinal != later.Native.AdmissionOrdinal || old.Cut.SourceID != later.Cut.SourceID && !emptyAtStart || old.Cut.Observed.Bytes > later.Cut.Observed.Bytes || old.Cut.Observed.Bytes == later.Cut.Observed.Bytes && old.Cut.Observed.SHA256 != later.Cut.Observed.SHA256 || old.Terminal != nil && captureHash(old.Terminal) != captureHash(later.Terminal) || old.Native.PreCarrier != nil && !reflect.DeepEqual(old.Native.PreCarrier, later.Native.PreCarrier) {
			return false, recordingPrefixError("source/domain prefix changed")
		}
		if old.PreWindowIngressRetiredSeq != later.PreWindowIngressRetiredSeq {
			return false, recordingPrefixError("pre-window ingress changed")
		}
		if old.FailedDial != nil && (!reflect.DeepEqual(old.FailedDial, later.FailedDial) ||
			old.FailedDialHostSHA256 != later.FailedDialHostSHA256 || old.FailedDialNativeSHA256 != later.FailedDialNativeSHA256) {
			return false, recordingPrefixError("failed dial terminal domain changed")
		}
		if old.Native.ReservationTerminal != nil && !reflect.DeepEqual(old.Native.ReservationTerminal, later.Native.ReservationTerminal) {
			return false, recordingPrefixError("reservation terminal changed")
		}
		if old.PlanSourceScope != nil && (later.PlanSourceScope == nil ||
			!reflectRecordingPlanSourceScopeEqual(*old.PlanSourceScope, *later.PlanSourceScope)) {
			return false, recordingPrefixError("plan source scope changed")
		}
		if a := old.RetiredHost; a != nil {
			b := later.RetiredHost
			if b == nil || !reflect.DeepEqual(a.HostReceipt, b.HostReceipt) || captureHash(a.Host) != captureHash(b.Host) || a.Cut.SourceID != b.Cut.SourceID || a.Cut.Observed != b.Cut.Observed || a.Cut.Sent != b.Cut.Sent || a.Cut.HostWire != b.Cut.HostWire {
				return false, recordingPrefixError("retired host finite domain changed")
			}
		}
		if old.HeldFailedDial != nil {
			a := old.HeldFailedDial
			if b := later.HeldFailedDial; b != nil {
				if !reflect.DeepEqual(a.HostReceipt, b.HostReceipt) || captureHash(a.Host) != captureHash(b.Host) || !reflect.DeepEqual(a.Finite, b.Finite) || a.Cut.SourceID != b.Cut.SourceID || a.Cut.Observed != b.Cut.Observed || a.Cut.Sent != b.Cut.Sent || a.Cut.HostWire != b.Cut.HostWire {
					return false, recordingPrefixError("held failed dial finite domain changed")
				}
			} else if !reflect.DeepEqual(&a.Finite, later.FailedDial) || captureHash(a.Host) != later.FailedDialHostSHA256 {
				return false, recordingPrefixError("held failed dial terminal domain changed")
			}
		}
		if a := recordingConnectInput(old); a != nil {
			b := recordingConnectInput(later)
			if b == nil || a.PhysicalSource != b.PhysicalSource || a.ParentTunnelID != b.ParentTunnelID || a.TunnelID != b.TunnelID || a.Authority != b.Authority || a.Status != b.Status || a.Handoff != b.Handoff || !reflect.DeepEqual(a.HeaderAdmissions, b.HeaderAdmissions) || a.ChildWire.Bytes > b.ChildWire.Bytes || a.ChildWire.Bytes == b.ChildWire.Bytes && a.ChildWire.SHA256 != b.ChildWire.SHA256 {
				return false, recordingPrefixError("CONNECT domain prefix changed")
			}
		}
		if !recordingHTTP2PrefixContinues(old, later) {
			return false, recordingPrefixError("HTTP/2 stream prefix changed")
		}
		if !recordingHTTP1InterruptsContinue(old, later) {
			return false, recordingPrefixError("TLS HTTP1 interrupt inventory changed")
		}
		if proof, ok := startReads[old.Native.ConnectionID]; ok {
			entries := recordingHTTP1ContinuationEntries(old, proof)
			next := recordingHTTP1TLSInterrupts(later)
			if next == nil || len(next.Entries) < len(entries) || !slices.Equal(entries, next.Entries[:len(entries)]) {
				return false, recordingPrefixError("TLS HTTP1 joined read absent at stop")
			}
		}
		if first := old.Native.Current; first != nil && first.pendingFirstReadPrefix() {
			if next := later.Native.Current; next != nil && next.pendingFirstReadPrefix() && (next.PendingReadID != first.PendingReadID || next.PendingReadIssuedEpoch != first.PendingReadIssuedEpoch) {
				return false, recordingPrefixError("original pending first read changed")
			}
			if later.Native.PreCarrier != nil && later.Native.PreCarrier.FirstReadID != first.PendingReadID {
				return false, recordingPrefixError("original first read terminal changed")
			}
		}
		if len(old.Publications) > len(later.Publications) || !reflect.DeepEqual(old.Publications, later.Publications[:len(old.Publications)]) {
			return false, recordingPrefixError("domain publication prefix changed")
		}
		delete(domains, old.Native.ConnectionID)
	}
	for _, added := range domains {
		if added.Native.SourceEpoch < start.Producer.NextEpoch || added.Native.AdmissionOrdinal <= start.Producer.MarkerOrdinal {
			return false, recordingPrefixError("new source lacks post-start admission")
		}
	}
	for id, sequence := range sequences {
		if sequence > *recording.ThroughSeq {
			if _, ok := sets[1][id]; !ok {
				continue
			}
		}
		if sequence > recording.AfterSeq {
			publication, exists := sets[1][id]
			if !exists || publication.FirstPublicationSeq != sequence {
				return false, nil
			}
			if _, before := sets[0][id]; before {
				return false, recordingPrefixError("member already before start")
			}
		}
	}
	return true, nil
}

// Extra released gates may belong to positively admitted next-epoch sources,
// including identity work which has no selected carrier yet. Read the original
// reservation rows; a release disposition alone supplies no admission scope.
func (n *Netplane) recordingFutureNativeBirths(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt, releasedThrough uint64, refs *[]string) (map[string]iossimcapture.Event, error) {
	result := map[string]iossimcapture.Event{}
	for _, page := range r.SourceCursor.SourcePages {
		if page.Through <= cut.HistoryThrough {
			continue
		}
		if page.First >= releasedThrough {
			break
		}
		loaded, err := n.readHostCaptureSourcePage(ctx, r.WorkspaceID, page.EvidenceID)
		if err != nil {
			return nil, err
		}
		events := loaded.events
		if loaded.item.Hash != page.SHA256 || events[0].Sequence != page.First || events[len(events)-1].Sequence != page.Through {
			return nil, recordingPrefixError("future admission page")
		}
		for _, event := range events {
			if event.Sequence <= cut.HistoryThrough || event.Sequence >= releasedThrough || event.Data["event"] != "source_reserved" {
				continue
			}
			birth, err := hostRecordingBirth(event)
			if err != nil {
				return nil, err
			}
			id, _ := event.Data["connectionID"].(string)
			if !nativeCaptureConnectionIDValid(id) || birth.epoch < cut.NextEpoch || birth.ordinal <= cut.MarkerOrdinal {
				continue
			}
			eventID := fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, r.SourceCursor.JournalID, event.Sequence)
			original, _, err := n.loadHostCaptureSourceEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, event.Sequence, eventID, page.EvidenceID)
			if err != nil {
				return nil, err
			}
			if original.Data["checkpointContract"] != iossimcapture.CheckpointContract || captureHash(original) != captureHash(event) {
				return nil, recordingPrefixError("future admission row")
			}
			for _, key := range []string{"connection:" + id, "reservation:" + birth.reservation} {
				if _, exists := result[key]; exists {
					return nil, recordingPrefixError("duplicate future admission")
				}
				result[key] = event
			}
		}
		*refs = append(*refs, page.EvidenceID)
	}
	return result, nil
}

// Both product selection and coverage consume these same immutable proofs.
// A late publication never moves an original HEADERS start across a byte cut.
func (n *Netplane) recordingMembershipWindow(ctx context.Context, workspace string, recording attemptRecording, knowledgeThrough, proofThrough int64) (*recordingPrefixWindow, func(), error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", recording.BindingID, workspace, &binding); err != nil {
		return nil, func() {}, err
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return nil, func() {}, err
	}
	if !isHostCapture(session) {
		return nil, func() {}, nil
	}
	knowledge, proof := knowledgeThrough, proofThrough
	if knowledge == 0 {
		seq, err := n.DB.Seq(ctx)
		if err != nil {
			return nil, func() {}, err
		}
		knowledge, err = strconv.ParseInt(seq, 10, 64)
		if err != nil {
			return nil, func() {}, err
		}
		proof = knowledge
	} else if proof == 0 {
		return nil, func() {}, errors.New("NETWORK_RECORDING_SOURCE_PROOF_MISSING")
	}
	window, release, err := n.readRecordingPrefixWindow(ctx, workspace, recording, knowledge, proof)
	return &window, release, err
}

func (n *Netplane) recordingFlowMembership(ctx context.Context, workspace string, recording attemptRecording, window *recordingPrefixWindow, flow contracts.Flow, firstPublication int64) (member, known bool, err error) {
	if window == nil || flow.Protocol != "HTTP/2.0" {
		return firstPublication > recording.AfterSeq && firstPublication <= *recording.ThroughSeq, true, nil
	}
	source, e := n.DB.GetNetworkFlowSource(ctx, workspace, flow.FlowID)
	if e != nil {
		return false, false, e
	}
	admission := source.Admission
	if admission == nil || admission.Protocol != "http2" || admission.HeadersReadTicket == 0 || flow.TransportFacts == nil || admission.DomainID != flow.TransportFacts.TunnelID {
		return false, false, nil
	}
	if firstPublication > *recording.ThroughSeq {
		_, outside := window.FutureBirths["connection:"+source.NativeConnectionID]
		for _, domain := range window.Stop.Prefix.Domains {
			if domain.Native.ConnectionID != source.NativeConnectionID || domain.Cut.SourceID != source.TunnelID {
				continue
			}
			if recordingDomainHasEmptyApplicationInput(domain, admission.DomainID) {
				outside = true
			}
		}
		// A later host publication alone cannot exclude buffered pre-cut input.
		// Require the original next-epoch Native reservation or a proven empty
		// application prefix, and its exact current source association.
		if outside && source.CaptureID == window.Stop.Prefix.Producer.CaptureID && source.SourceGeneration == window.Stop.Prefix.Producer.Generation &&
			source.SourceKind == store.NetworkSourceIngress && source.BindingID == recording.BindingID && source.AttemptID == recording.AttemptID &&
			source.WorkspaceID == workspace && source.NativeConnectionID == flow.TransportFacts.NativeConnectionID {
			var birth contracts.Binding
			if _, err := n.DB.GetInWorkspace(ctx, "binding", source.SourceBindingID, workspace, &birth); err != nil {
				return false, false, err
			}
			linked, err := n.verifyFlowSource(ctx, workspace, flow, birth, source.TunnelID, source.NativeConnectionID)
			return false, linked, err
		}
	}
	for _, domain := range window.Stop.Prefix.Domains {
		if domain.PreWindowIngressRetiredSeq > firstPublication && firstPublication > 0 &&
			domain.Cut.SourceID == source.TunnelID && domain.Native.ConnectionID == source.NativeConnectionID {
			for _, publication := range domain.Publications {
				if publication.FirstPublicationSeq == firstPublication && publication.Admission == *admission {
					return false, true, nil
				}
			}
		}
		stop := recordingProtocolInput(domain)
		if stop == nil || !stop.HTTP2 || stop.DomainID != admission.DomainID || domain.Native.ConnectionID != source.NativeConnectionID {
			continue
		}
		if admission.HeadersStartOffset >= stop.Client.Bytes {
			return false, true, nil
		}
		var startBytes int64
		for _, old := range window.Start.Prefix.Domains {
			if old.Native.ConnectionID != domain.Native.ConnectionID {
				continue
			}
			start := recordingProtocolInput(old)
			if start != nil && start.HTTP2 && start.DomainID == stop.DomainID {
				startBytes = start.Client.Bytes
			} else if recordingDomainHasEmptyApplicationInput(old, stop.DomainID) {
				startBytes = 0
			} else {
				return false, false, nil
			}
		}
		for _, stream := range stop.Streams {
			if stream.Admission == *admission && stream.HeadersStartOffset == admission.HeadersStartOffset && stream.HeadersReadTicket == admission.HeadersReadTicket {
				return stream.HeadersStartOffset >= startBytes, true, nil
			}
		}
		if stream, ok := window.LateStreams[*admission]; ok {
			return stream.HeadersStartOffset >= startBytes, true, nil
		}
		// An actual publication may arrive after stop. Without an immutable parser
		// resolution its original pending obligation still prevents completeness.
		return false, false, nil
	}
	return false, false, nil
}

func http2ResolutionBindsPrefix(proof *http2AdmissionResolution, v *recordingProtocolView) bool {
	if proof == nil || v == nil || !v.HTTP2 || v.Pending == nil || proof.DomainID != v.DomainID || len(proof.Retained) < len(v.Retained) || !bytes.Equal(proof.Retained[:len(v.Retained)], v.Retained) {
		return false
	}
	for _, claim := range proof.Claims {
		if claim.CheckpointID == v.CheckpointID && claim.Client == v.Client && claim.Pending == *v.Pending && claim.ResolvedThrough >= v.Client.Bytes && claim.ResolvedThrough <= proof.Client.Bytes {
			return true
		}
	}
	return false
}

// Resolutions are immutable publications of the original parser, read at the
// knowledge cursor. They explain a frozen pending cut without extending it.
func (n *Netplane) resolveRecordingHTTP2Pending(ctx context.Context, workspace string, recording attemptRecording, window *recordingPrefixWindow, releases *[]func()) error {
	window.LateStreams = map[store.NetworkRequestAdmission]http2LiveRequestStream{}
	domains := map[string]recordingHostInputDomain{}
	pending := map[string]*recordingProtocolView{}
	for _, domain := range window.Stop.Prefix.Domains {
		v := recordingProtocolInput(domain)
		if v != nil && v.HTTP2 {
			domains[v.DomainID] = domain
			if v.Pending != nil {
				pending[v.DomainID] = v
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}
	publications, err := n.DB.NetworkFlowFirstPublications(ctx, workspace, recording.BindingID, window.KnowledgeThrough)
	if err != nil {
		return err
	}
	type original struct {
		source   store.NetworkFlowSource
		sequence int64
	}
	originals := map[string][]original{}
	resolved := map[string]*http2AdmissionResolution{}
	for _, publication := range publications {
		source, err := n.DB.GetNetworkFlowSource(ctx, workspace, publication.FlowID)
		if err != nil {
			return err
		}
		a := source.Admission
		if a == nil || a.Protocol != "http2" {
			continue
		}
		domain, exists := domains[a.DomainID]
		if !exists || source.NativeConnectionID != domain.Native.ConnectionID || source.CaptureID != window.Stop.Prefix.Producer.CaptureID || source.SourceGeneration != window.Stop.Prefix.Producer.Generation || source.BindingID != recording.BindingID || source.AttemptID != recording.AttemptID || source.WorkspaceID != workspace || source.TunnelID != domain.Cut.SourceID {
			continue
		}
		if source.SourceKind != store.NetworkSourceIngress {
			return recordingPrefixError("late admission source kind")
		}
		var flow contracts.Flow
		if _, err := n.DB.GetInWorkspace(ctx, "flow", source.FlowID, workspace, &flow); err != nil {
			return err
		}
		if flow.TransportFacts == nil || flow.TransportFacts.TunnelID != a.DomainID || flow.TransportFacts.NativeConnectionID != source.NativeConnectionID || flow.Protocol != "HTTP/2.0" || flow.SessionID != source.SessionID || flow.DeviceID != source.DeviceID || flow.Generation != source.RulesGeneration {
			return recordingPrefixError("late admission flow source")
		}
		var birth contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", source.SourceBindingID, workspace, &birth); err != nil {
			return err
		}
		linked, err := n.verifyFlowSource(ctx, workspace, flow, birth, domain.Cut.SourceID, source.NativeConnectionID)
		if err != nil {
			return err
		}
		if !linked {
			return recordingPrefixError("late admission source association")
		}
		originals[a.DomainID] = append(originals[a.DomainID], original{source: source, sequence: publication.Sequence})
		proof, ref, release, err := n.readHTTP2AdmissionResolution(ctx, workspace, source)
		if err != nil {
			return err
		}
		*releases = append(*releases, release)
		if !http2ResolutionBindsPrefix(proof, recordingProtocolInput(domain)) {
			continue
		}
		if old := resolved[a.DomainID]; old == nil || old.Client.Bytes < proof.Client.Bytes {
			resolved[a.DomainID] = proof
		}
		window.EvidenceRefs = append(window.EvidenceRefs, ref)
	}
	for domainID, v := range pending {
		proof := resolved[domainID]
		if proof == nil {
			window.markIncomplete("http2_pending_unresolved:" + domainID)
			continue
		}
		_, parsed, origins, _, err := parseHTTP2FrozenPrefix(proof.Retained, proof.Client.Bytes, proof.Client.Bytes)
		if err != nil {
			return err
		}
		domain := domains[domainID]
		accounted := map[uint32]bool{}
		for _, stream := range v.Streams {
			accounted[stream.StreamID] = true
		}
		for _, row := range originals[domainID] {
			a := row.source.Admission
			if a.HeadersStartOffset >= v.Client.Bytes {
				continue
			}
			for streamID, origin := range origins {
				if origin != a.HeadersStartOffset || a.HeadersReadTicket == 0 || !validLowerSHA256(a.RequestSHA256) {
					continue
				}
				accounted[streamID] = true
				already := false
				for _, old := range domain.Publications {
					if old.Admission == *a {
						already = true
					}
				}
				if already {
					continue
				}
				// A later resolution never changes the frozen stop END_STREAM fact.
				window.LateStreams[*a] = http2LiveRequestStream{HeadersStartOffset: origin, HeadersReadTicket: a.HeadersReadTicket, StreamID: streamID, Origin: "http2_headers", Admission: *a, RequestEndStream: false, RequestSHA256: a.RequestSHA256}
				window.LatePublications = append(window.LatePublications, store.NetworkRequestPublication{Admission: *a, Source: row.source, FirstPublicationSeq: row.sequence})
			}
		}
		for streamID := range parsed {
			if origins[streamID] < v.Client.Bytes && !accounted[streamID] {
				window.markIncomplete(fmt.Sprintf("http2_stream_unaccounted:%s:%d", domainID, streamID))
			}
		}
	}
	return nil
}

// The serialized proof records the original cut's identity partition. It is
// never reconstructed from later terminal errors or from equal timeout text.
func verifyRecordingConnectReadPartition(p *recordingConnectInputPrefix, domain recordingHostInputDomain) bool {
	q := p.ReadPartition
	if q == nil || q.Contract != "go_connect_original_read_partition_v1" || q.ParentDomainID != p.ParentTunnelID || q.ChildDomainID != p.TunnelID || q.ParentCount < 0 || q.ChildCount < 0 || q.PhysicalErrors != q.ParentCount+q.ChildCount || len(q.Slots) != q.PhysicalErrors || int64(q.PhysicalErrors) != domain.HTTP1ReadInterruptWireErrors || len(q.Parent) != q.ParentCount {
		return false
	}
	parentLimit := inputCheckpointPrefix{Bytes: p.Handoff.HeaderBytes, SHA256: p.Handoff.HeaderSHA256}
	plain := func(entries []retiredReadInterrupt, domainID string, limit inputCheckpointPrefix, allowHijack bool) bool {
		var ticket uint64
		var size int64
		for i, e := range entries {
			if e.Contract != "go_http_owned_read_interrupt_v1" || e.DomainID != domainID || !e.ReadJoined || !e.DeadlineRestored || e.Read.Ticket <= ticket || e.Read.Bytes != 0 || e.Read.Error == "" || e.Client.Bytes < size || e.Client.Bytes > limit.Bytes || !validLowerSHA256(e.Client.SHA256) || e.Client.Bytes == limit.Bytes && e.Client.SHA256 != limit.SHA256 {
				return false
			}
			if e.Kind == "hijack" {
				if !allowHijack || i != len(entries)-1 || e.Client != limit {
					return false
				}
			} else if e.Kind != "http1_background_abort" {
				return false
			}
			ticket, size = e.Read.Ticket, e.Client.Bytes
		}
		return true
	}
	if !plain(q.Parent, q.ParentDomainID, parentLimit, true) || len(q.Parent) > len(p.HeaderAdmissions) {
		return false
	}
	childErrors := []string{}
	if p.EmptyChildWire {
		if p.Live != nil || q.ChildCount != 0 || len(q.Child) != 0 || q.ChildTLS != nil {
			return false
		}
	} else if p.Live == nil {
		return false
	} else if p.Live.TLS != nil {
		if len(q.Child) != 0 || !reflect.DeepEqual(q.ChildTLS, p.Live.TLS.HTTP1Interrupts) {
			return false
		}
		if q.ChildTLS != nil {
			if q.ChildTLS.DomainID != p.TunnelID || !verifyTLSHTTP1InterruptInventory(q.ChildTLS, p.Live.TLS.Wire, p.Live.TLS.Application) {
				return false
			}
			for _, e := range q.ChildTLS.Entries {
				childErrors = append(childErrors, e.WireRead.Error)
			}
		}
	} else {
		if q.ChildTLS != nil || !plain(q.Child, p.TunnelID, p.Input.Input, false) || len(q.Child) > len(p.Live.Admissions) {
			return false
		}
		for _, e := range q.Child {
			childErrors = append(childErrors, e.Read.Error)
		}
	}
	if len(childErrors) != q.ChildCount {
		return false
	}
	qualified := p.Input.ReadQualification
	if qualified == nil || qualified.Contract != "go_connect_original_input_read_qualification_v1" || qualified.CheckpointID != p.Input.CheckpointID || qualified.ParentTunnelID != p.ParentTunnelID || qualified.TunnelID != p.TunnelID || qualified.Cut != p.Input.Combined || len(qualified.Reads) != q.ChildCount {
		return false
	}
	var inputTicket uint64
	var previousBytes int64
	var childOrdered []error
	for index, read := range qualified.Reads {
		if read.ChildIndex != index || read.Read.Ticket <= inputTicket || read.Read.Bytes != 0 || read.Read.Error != childErrors[index] || read.Input.Bytes < previousBytes || read.Input.Bytes > p.Input.Input.Bytes || read.Combined.Bytes != p.Handoff.HeaderBytes+read.Input.Bytes || read.Combined.Bytes > p.Input.Combined.Bytes || !validLowerSHA256(read.Input.SHA256) || !validLowerSHA256(read.Combined.SHA256) || read.Input.Bytes == p.Input.Input.Bytes && read.Input != p.Input.Input || read.Combined.Bytes == p.Input.Combined.Bytes && read.Combined != p.Input.Combined {
			return false
		}
		if q.ChildTLS != nil {
			if read.Input != q.ChildTLS.Entries[index].Wire {
				return false
			}
		} else if read.Input != q.Child[index].Client {
			return false
		}
		inputTicket, previousBytes = read.Read.Ticket, read.Input.Bytes
		childOrdered = append(childOrdered, errors.New(read.Read.Error))
	}
	childText := ""
	if err := errors.Join(childOrdered...); err != nil {
		childText = err.Error()
	}
	if qualified.ReadError != childText {
		return false
	}
	nextParent, nextChild := 0, 0
	var ordered []error
	for _, slot := range q.Slots {
		switch slot.Owner {
		case "parent":
			if slot.Index != nextParent || slot.Index >= len(q.Parent) {
				return false
			}
			ordered = append(ordered, errors.New(q.Parent[slot.Index].Read.Error))
			nextParent++
		case "child":
			if slot.Index != nextChild || slot.Index >= len(childErrors) {
				return false
			}
			ordered = append(ordered, errors.New(childErrors[slot.Index]))
			nextChild++
		default:
			return false
		}
	}
	text := ""
	if err := errors.Join(ordered...); err != nil {
		text = err.Error()
	}
	return nextParent == q.ParentCount && nextChild == q.ChildCount && text == domain.WireReadError
}
