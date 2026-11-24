package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/netip"
	"reflect"
	"syscall"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// This is an execution receipt, not a classification of a diagnostic string.
// Only the original dial's actual net.Dialer result can set ConnectRefused.
type transparentDialTask struct {
	ResultPublished     bool   `json:"resultPublished"`
	Ticket              uint64 `json:"ticket"`
	Network             string `json:"network"`
	Destination         string `json:"destination"`
	DirectReturned      bool   `json:"directReturned"`
	ConnectRefused      bool   `json:"connectRefused"`
	ContextLiveAtResult bool   `json:"contextLiveAtResult"`
	FallbackStarted     bool   `json:"fallbackStarted"`
	ConnectionReturned  bool   `json:"connectionReturned"`
	Returned            bool   `json:"returned"`
	Result              string `json:"result"`
}

type transparentDialLifecycle struct {
	Contract              string              `json:"contract"`
	Started               uint64              `json:"started"`
	Returned              uint64              `json:"returned"`
	Succeeded             uint64              `json:"succeeded"`
	Failed                uint64              `json:"failed"`
	ConnectionsReturned   uint64              `json:"connectionsReturned"`
	ConnectionsRegistered uint64              `json:"connectionsRegistered"`
	AdmissionClosed       bool                `json:"admissionClosed"`
	TasksJoined           bool                `json:"tasksJoined"`
	ConnectionsRemaining  int                 `json:"connectionsRemaining"`
	First                 transparentDialTask `json:"first"`
}

type opaquePumpLifecycle struct {
	DialTicket             uint64 `json:"dialTicket"`
	Returned               bool   `json:"returned"`
	FailedDialWithoutRelay bool   `json:"failedDialWithoutRelay"`
	RelayStarted           uint64 `json:"relayStarted"`
	RelayJoined            uint64 `json:"relayJoined"`
}

type hostFailedDialRetirement struct {
	Contract               string                               `json:"contract"`
	SourceCloseCompleted   bool                                 `json:"sourceCloseCompleted"`
	UpstreamCloseCompleted bool                                 `json:"upstreamCloseCompleted"`
	Pump                   opaquePumpLifecycle                  `json:"pump"`
	Initial                store.NetworkTransportEvidenceRecord `json:"initial"`
	Retirement             store.NetworkTransportEvidenceRecord `json:"retirement"`
}

type opaqueRetirementArchive struct {
	Initial    store.NetworkTransportEvidenceRecord
	Retirement store.NetworkTransportEvidenceRecord
}

type recordingFailedDialDomain struct {
	Contract  string                              `json:"contract"`
	Input     inputCheckpointPrefix               `json:"input"`
	Exclusion store.NetworkRequestDomainExclusion `json:"exclusion"`
}

func typedConnectRefused(err error) bool {
	var op *net.OpError
	var errno syscall.Errno
	return errors.As(err, &op) && op.Op == "dial" && errors.As(err, &errno) && errno == syscall.ECONNREFUSED
}

// Caller holds ingress.mu, the same fence which precedes dials.Wait.
func (t *transparentIngress) beginDialTask(network string) transparentDialTask {
	t.dialLifecycle.Started++
	task := transparentDialTask{Ticket: t.dialLifecycle.Started, Network: network}
	if t.opaquePump != nil && t.opaquePump.DialTicket == 0 {
		t.opaquePump.DialTicket = task.Ticket
	}
	return task
}

func (t *transparentIngress) endDialTask(task transparentDialTask, result net.Conn, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	task.Returned = true
	if err == nil && result != nil {
		task.Result = "connected"
		t.dialLifecycle.Succeeded++
	} else {
		task.Result = "failed"
		t.dialLifecycle.Failed++
	}
	t.dialLifecycle.Returned++
	if task.Ticket == 1 {
		t.dialLifecycle.First = task
	}
}

func (t *transparentIngress) dialLifecycleSnapshot() transparentDialLifecycle {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.dialLifecycle
	f.Contract = "go_transparent_dial_lifecycle_v1"
	f.AdmissionClosed = t.closed
	f.ConnectionsRemaining = len(t.upstream)
	return f
}

func (t *transparentIngress) failedDialSnapshot(host *tcpHostReceipt) *hostFailedDialRetirement {
	t.mu.Lock()
	if t.opaquePump == nil || t.opaqueArchive == nil {
		t.mu.Unlock()
		return nil
	}
	proof := &hostFailedDialRetirement{Contract: "go_transparent_failed_dial_retirement_v1", SourceCloseCompleted: t.sourceCloseCompleted, UpstreamCloseCompleted: t.upstreamCloseCompleted, Pump: *t.opaquePump, Initial: t.opaqueArchive.Initial, Retirement: t.opaqueArchive.Retirement}
	t.mu.Unlock()
	host.FailedDial = proof
	if !validFailedDialHost(host) {
		host.FailedDial = nil
		return nil
	}
	return proof
}

// A successful connection, hostname race, selected route, channel, cancellation,
// or unjoined task cannot use this finite never-connected contract. The normal
// successful transport still requires its own EOF and request parser proofs.
func validFailedDialHost(host *tcpHostReceipt) bool {
	p, l := host.FailedDial, host.DialLifecycle
	if p == nil || l == nil || p.Contract != "go_transparent_failed_dial_retirement_v1" || l.Contract != "go_transparent_dial_lifecycle_v1" ||
		host.Protocol != "opaque" || host.Connect != nil || host.Cancelled || host.CloseError != "" || host.Terminal != "transparent_upstream_unavailable" || host.Wire == nil || !host.Wire.Valid(tcpHostStreamProducer) || host.Wire.ReadError != "" || host.WireReadErrors != 0 || host.HTTP1ReadInterruptWireErrors != 0 || host.DecodedRequests != 0 || host.TLSHandshakeComplete || host.TLSRecordBoundaries || len(host.HTTPRetirement) != 0 ||
		!p.SourceCloseCompleted || !p.UpstreamCloseCompleted || !l.AdmissionClosed || !l.TasksJoined || l.Started != 1 || l.Returned != 1 || l.Succeeded != 0 || l.Failed != 1 || l.ConnectionsReturned != 0 || l.ConnectionsRegistered != 0 || l.ConnectionsRemaining != 0 ||
		l.First.Ticket != 1 || !l.First.Returned || l.First.Result != "failed" || !l.First.ResultPublished || l.First.Network != "tcp" || !l.First.DirectReturned || !l.First.ConnectRefused || !l.First.ContextLiveAtResult || l.First.ConnectionReturned || l.First.FallbackStarted ||
		!p.Pump.Returned || !p.Pump.FailedDialWithoutRelay || p.Pump.DialTicket != l.First.Ticket || p.Pump.RelayStarted != 0 || p.Pump.RelayJoined != 0 {
		return false
	}
	endpoint, err := netip.ParseAddrPort(l.First.Destination)
	if err != nil || !endpoint.IsValid() || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" || l.First.Destination != host.ApplicationEndpoint || host.OriginalDestination != "" {
		return false
	}
	i, r := p.Initial, p.Retirement
	return i.NetworkTransportIdentity == host.NetworkTransportIdentity && r.NetworkTransportIdentity == host.NetworkTransportIdentity &&
		i.Kind == "chunk" && i.StreamLayer == transportLayerTCP && i.Direction == "device_to_upstream" && i.Sequence == 1 && i.Offset == 0 && i.PreviousHash == "" && i.Size > 0 && i.Size == host.Wire.ReadBytes && i.PayloadHash == host.Wire.ReadSHA256 && validLowerSHA256(i.PayloadHash) && validLowerSHA256(i.MetadataHash) && len(i.EvidenceRefs) == 2 && i.RequestDomainExclusion != nil &&
		r.Kind == "retirement" && r.StreamLayer == transportLayerTCP && len(r.EvidenceRefs) == 1 && validLowerSHA256(r.MetadataHash)
}

// The current producer keeps the original committed records, not a new prefix
// copied out of a later terminal. Absence of this contract remains unresolved.
func (n *Netplane) recordingFailedDial(ctx context.Context, workspace string, binding contracts.Binding, host *tcpHostReceipt, source hostRecordingNativeSource, cut hostCaptureCheckpointReceipt, through int64) (*recordingFailedDialDomain, []string, error) {
	native := source.Terminal
	if !validFailedDialHost(host) || !native.hostDeliveredPrefixMatches(host) || source.Closed != native.Closed {
		return nil, nil, nil
	}
	if current := source.Current; current == nil {
		if native.Closed.Sequence > cut.HistoryThrough {
			return nil, nil, nil
		}
	} else {
		// A roster member can finish its request side while settling. Its original
		// joined terminal must already belong to the verified held cut and
		// have the same observed and sent prefix. A later close as a result
		// of release or cancellation cannot supply this terminal proof.
		status := cut.CurrentStatus.Checkpoint
		if !recordingCheckpointStatusMatches(cut, status, "held", "") || native.Closed.Sequence <= current.Marker.Sequence ||
			native.Closed.Sequence > status.JournalThrough || !current.matchesTerminalRequestPrefix(native) {
			return nil, nil, nil
		}
	}
	return n.recordingFailedDialPrefix(ctx, workspace, binding, host, native.ConnectionID, through)
}

func (n *Netplane) verifyRecordingFailedDialReference(ctx context.Context, workspace string, binding contracts.Binding, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, native *hostCaptureTCPTerminal, through int64) error {
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, domain.Native.ConnectionID, through)
	if err != nil {
		return err
	}
	if record == nil || len(record.EvidenceRefs) == 0 {
		return errors.New("NETWORK_RECORDING_TERMINAL_HOST_RECEIPT_MISSING")
	}
	host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
	if err != nil {
		return err
	}
	if host.Wire == nil || !host.MatchesBinding(workspace, binding) || captureHash(host) != domain.FailedDialHostSHA256 ||
		!recordingRefsContain(domain.EvidenceRefs, record.EvidenceRefs) {
		return recordingPrefixError("failed dial host receipt")
	}
	wantCut := inputCheckpointCut{SourceID: host.TunnelID,
		Observed: inputCheckpointPrefix{Bytes: native.ClientReadBytes, SHA256: native.ClientObservedSHA256},
		Sent:     inputCheckpointPrefix{Bytes: native.ClientSendCompletedBytes, SHA256: native.ClientSendCompletedSHA256},
		HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
	if domain.Cut != wantCut || domain.FailedDial.Input != wantCut.HostWire {
		return recordingPrefixError("failed dial terminal B/C/W")
	}
	source := domain.Native
	source.Terminal = native
	original, refs, err := n.recordingFailedDial(ctx, workspace, binding, host, source, cut, through)
	if err != nil {
		return err
	}
	if original == nil || !reflect.DeepEqual(original, domain.FailedDial) || !recordingRefsContain(domain.EvidenceRefs, refs) {
		return recordingPrefixError("failed dial request exclusion")
	}
	return nil
}

// The finite offset-zero proof is shared by two distinct lifecycle phases.
// Its caller must separately prove an original native terminal at the cut or
// the exact current native hold. A later EOF cannot supply phase authority.
func (n *Netplane) recordingFailedDialPrefix(ctx context.Context, workspace string, binding contracts.Binding, host *tcpHostReceipt, connectionID string, through int64) (*recordingFailedDialDomain, []string, error) {
	// Both callers already loaded and verified the exact original host
	// receipt under their own knowledge boundary. Do not read it twice while
	// the producer hold is running.
	p := host.FailedDial
	initial, err := n.DB.NetworkTransportInitialChunk(ctx, workspace, binding.BindingID, connectionID, through)
	if err != nil {
		return nil, nil, err
	}
	if initial == nil || !reflect.DeepEqual(*initial, p.Initial) {
		return nil, nil, errors.New("NETWORK_RECORDING_FAILED_DIAL_INITIAL_CHANGED")
	}
	valid, err := n.verifyRequestDomainExclusion(ctx, workspace, *initial)
	if err != nil || !valid {
		return nil, nil, err
	}
	raw, item, release, err := n.Evidence.ReadOwned(ctx, p.Retirement.EvidenceRefs[0], workspace)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	var retired opaqueRetirementMetadata
	if item.Kind != "network_transport_retirement" || item.Hash != p.Retirement.MetadataHash || digest.Hash(raw) != item.Hash || contracts.DecodeJSON(raw, &retired) != nil || retired.Version != 1 || retired.NetworkTransportIdentity != host.NetworkTransportIdentity || retired.StreamLayer != transportLayerTCP || retired.ApplicationEndpoint != host.ApplicationEndpoint || retired.OriginalDestination != "" || retired.TLSApplication != nil || retired.Cancelled || retired.ProtocolDecoded || retired.RelayTerminal != host.Terminal {
		return nil, nil, errors.New("NETWORK_RECORDING_FAILED_DIAL_RETIREMENT_INVALID")
	}
	out, in := retired.DeviceToUpstream, retired.UpstreamToDevice
	if out.Direction != "device_to_upstream" || out.ReadBytes != initial.Size || out.CommittedBytes != initial.Size || out.RelayedBytes != 0 || out.ChunkCount != 1 || out.LastMetadataHash != initial.MetadataHash || !out.AllObservedBytesPersisted || out.ReadError != "" || out.CopyError != "" || out.CaptureError != "" ||
		in != (opaqueDirectionFacts{Direction: "upstream_to_device"}) {
		return nil, nil, errors.New("NETWORK_RECORDING_FAILED_DIAL_PREFIX_INCOMPLETE")
	}
	refs := append([]string{}, p.Initial.EvidenceRefs...)
	refs = append(refs, p.Retirement.EvidenceRefs...)
	return &recordingFailedDialDomain{Contract: "network_recording_failed_dial_domain_v1", Input: inputCheckpointPrefix{Bytes: initial.Size, SHA256: initial.PayloadHash}, Exclusion: *initial.RequestDomainExclusion}, refs, nil
}

// JSON presence is part of this new proof. A missing zero/false member is not
// an observation of the original task, source close or opaque pump.
func failedDialFieldsPresent(body []byte) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || !requiredJSONFields(envelope["failedDial"], "contract", "sourceCloseCompleted", "upstreamCloseCompleted", "pump", "initial", "retirement") || !requiredJSONFields(envelope["dialLifecycle"], "contract", "started", "returned", "succeeded", "failed", "connectionsReturned", "connectionsRegistered", "admissionClosed", "tasksJoined", "connectionsRemaining", "first") {
		return false
	}
	var failed, lifecycle map[string]json.RawMessage
	_ = json.Unmarshal(envelope["failedDial"], &failed)
	_ = json.Unmarshal(envelope["dialLifecycle"], &lifecycle)
	return requiredJSONFields(failed["pump"], "dialTicket", "returned", "failedDialWithoutRelay", "relayStarted", "relayJoined") && requiredJSONFields(lifecycle["first"], "ticket", "network", "destination", "directReturned", "connectRefused", "contextLiveAtResult", "fallbackStarted", "connectionReturned", "returned", "result", "resultPublished")
}

// Native remains a current, gated source in this phase. Host has irrevocably
// ended its original reader, joined its actual dial and pump, and published the
// finite unrelayed domain. No Native EOF or opaque parser lease is invented.
type recordingHeldFailedDialDomain struct {
	Contract    string                               `json:"contract"`
	Cut         inputCheckpointCut                   `json:"cut"`
	HostReceipt store.NetworkTransportEvidenceRecord `json:"hostReceipt"`
	Host        *tcpHostReceipt                      `json:"host"`
	Finite      recordingFailedDialDomain            `json:"finite"`
}

func (n *Netplane) recordingHeldFailedDial(ctx context.Context, workspace string, binding contracts.Binding, native hostRecordingNativeSource, cut inputCheckpointCut, through int64) (*recordingHeldFailedDialDomain, []string, error) {
	current := native.Current
	if cut.CheckpointID == "" || through <= 0 || current == nil || native.Terminal != nil || native.PreCarrier != nil || current.ConnectionID != native.ConnectionID || current.ReservationID != native.ReservationID || current.SourceEpoch != native.SourceEpoch || current.AdmissionOrdinal != native.AdmissionOrdinal || current.Selected != native.Selected || current.Connected != native.Connected || current.InputPrefixState != "carrier" || current.HostAssociation != "connected" || current.ObservedOffset == 0 || current.ObservedOffset > math.MaxInt64 || current.ObservedOffset != current.SendCompletedOffset || current.ObservedSHA256 != current.SendCompletedSHA256 || !validLowerSHA256(current.ObservedSHA256) || current.Marker.EventID == "" || current.Settled.EventID == "" {
		return nil, nil, nil
	}
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, native.ConnectionID, through)
	if err != nil || record == nil {
		return nil, nil, err
	}
	host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
	if err != nil {
		return nil, nil, err
	}
	if !host.MatchesBinding(workspace, binding) || host.NativeConnectionID != native.ConnectionID || host.TunnelID == "" || !validFailedDialHost(host) {
		return nil, nil, nil
	}
	observed := inputCheckpointPrefix{Bytes: int64(current.ObservedOffset), SHA256: current.ObservedSHA256}
	actual := inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: host.TunnelID, Observed: observed, Sent: observed, HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
	if actual.HostWire != observed || cut.SourceID != "" && cut != actual {
		return nil, nil, nil
	}
	finite, refs, err := n.recordingFailedDialPrefix(ctx, workspace, binding, host, native.ConnectionID, through)
	if err != nil || finite == nil {
		return nil, nil, err
	}
	refs = append(refs, record.EvidenceRefs...)
	return &recordingHeldFailedDialDomain{Contract: "network_recording_held_failed_dial_v1", Cut: actual, HostReceipt: *record, Host: host, Finite: *finite}, refs, nil
}

func (n *Netplane) verifyRecordingHeldFailedDial(ctx context.Context, workspace string, binding contracts.Binding, producer hostCaptureCheckpointReceipt, native hostRecordingNativeSource, proof *recordingHeldFailedDialDomain, through int64) (bool, error) {
	if proof == nil || proof.Contract != "network_recording_held_failed_dial_v1" || producer.WorkspaceID != workspace || producer.BindingID != binding.BindingID || producer.SessionID != binding.SessionID || producer.DeviceID != binding.DeviceID || proof.Cut.CheckpointID != producer.CheckpointID || producer.ReleaseState != "held" || producer.Released.EventID != "" || len(producer.SourceReleases) != 0 || native.Current == nil || native.Terminal != nil || proof.Host == nil {
		return false, nil
	}
	matched := false
	for _, source := range producer.Sources {
		if source.ConnectionID == native.ConnectionID {
			if matched || !reflect.DeepEqual(source, *native.Current) {
				return false, nil
			}
			matched = true
		}
	}
	if !matched || native.SourceEpoch > producer.CutEpoch || native.AdmissionOrdinal >= producer.MarkerOrdinal || producer.NextEpoch != producer.CutEpoch+1 || producer.HistoryThrough >= producer.Started.Sequence || native.Current.Marker.Sequence < producer.Started.Sequence || native.Current.Settled.Sequence > producer.SealSequence {
		return false, nil
	}
	original, _, err := n.recordingHeldFailedDial(ctx, workspace, binding, native, proof.Cut, through)
	if err != nil {
		return false, err
	}
	// Lookup at the actual committed boundary excludes later Host terminal
	// publications. The separately verified native release must join this same
	// checkpoint and boundary; post-cancel EOF is neither read nor accepted here.
	if original == nil || captureHash(original.Host) != captureHash(proof.Host) {
		return false, nil
	}
	// Host JSON presence was just independently reverified. Its private
	// derived flag is intentionally not serialized into the saved proof.
	actual, saved := *original, *proof
	actual.Host, saved.Host = nil, nil
	return reflect.DeepEqual(actual, saved), nil
}
