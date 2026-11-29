package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

const recordingHostPrefixContract = "network_host_recording_input_prefix_v4"

// Only pending identities and live relays occupy native checkpoint gates.
// Previously closed sources still need proof, but do not occupy those gates.
const recordingCheckpointHeldSourceLimit = 1024

// A host checkpoint serializes the native cut, evidence publication and native
// release across every simulator/VM capture sharing the Mac extension. Four
// concurrent targets were measured just over five seconds, so use one explicit
// deadline with enough headroom for both the native gate and caller wait.
const recordingHostCheckpointDuration = 15 * time.Second

var errRecordingHostCheckpointDeadline = errors.New("NETWORK_RECORDING_CHECKPOINT_DEADLINE_EXCEEDED")

// One physical source, with the transferred header and child prefix in their
// original domains. No child offset is presented as another native TCP cut.
type recordingConnectInputPrefix struct {
	ReadPartition    *connectReadErrorPartition      `json:"readPartition"`
	Contract         string                          `json:"contract"`
	PhysicalSource   store.NetworkTransportIdentity  `json:"physicalSource"`
	ParentTunnelID   string                          `json:"parentTunnelId"`
	TunnelID         string                          `json:"tunnelId"`
	Authority        string                          `json:"authority"`
	Status           int                             `json:"status"`
	Handoff          connectProtocolHandoff          `json:"handoff"`
	HeaderAdmissions []store.NetworkRequestAdmission `json:"headerAdmissions"`
	Input            connectInputPrefixAck           `json:"input"`
	Cut              inputCheckpointCut              `json:"cut"`
	Live             *liveInputCheckpointFacts       `json:"live,omitempty"`
	EmptyChildWire   bool                            `json:"emptyChildWire,omitempty"`
}

type recordingHostInputDomain struct {
	FailedDial                   *recordingFailedDialDomain        `json:"failedDial,omitempty"`
	FailedDialHostSHA256         string                            `json:"failedDialHostSha256,omitempty"`
	FailedDialNativeSHA256       string                            `json:"failedDialNativeSha256,omitempty"`
	HeldFailedDial               *recordingHeldFailedDialDomain    `json:"heldFailedDial,omitempty"`
	RetiredHost                  *recordingRetiredHostDomain       `json:"retiredHost,omitempty"`
	Connect                      *recordingConnectInputPrefix      `json:"connect,omitempty"`
	PlanSourceScope              *recordingPlanSourceScope         `json:"planSourceScope,omitempty"`
	Native                       hostRecordingNativeSource         `json:"native"`
	Cut                          inputCheckpointCut                `json:"cut"`
	Live                         *liveInputCheckpointFacts         `json:"live,omitempty"`
	Terminal                     *tcpHostReceipt                   `json:"terminal,omitempty"`
	PreWindowIngressRetiredSeq   int64                             `json:"preWindowIngressRetiredSeq,omitempty"`
	TLSPreapplication            *requestSourceGap                 `json:"tlsPreapplication,omitempty"`
	Publications                 []store.NetworkRequestPublication `json:"publications"`
	EvidenceRefs                 []string                          `json:"evidenceRefs"`
	WireReadError                string                            `json:"wireReadError,omitempty"`
	HTTP1ReadInterruptWireErrors int64                             `json:"http1ReadInterruptWireErrors,omitempty"`
}

type recordingRetiredHostDomain struct {
	Contract    string                               `json:"contract"`
	Cut         inputCheckpointCut                   `json:"cut"`
	HostReceipt store.NetworkTransportEvidenceRecord `json:"hostReceipt"`
	Host        *tcpHostReceipt                      `json:"host"`
}

type recordingHostPrefixHeader struct {
	Contract    string                       `json:"contract"`
	Phase       string                       `json:"phase"`
	RecordingID string                       `json:"recordingId"`
	BindingID   string                       `json:"bindingId"`
	Producer    hostCaptureCheckpointReceipt `json:"producer"`
}

type recordingHostPrefix struct {
	recordingHostPrefixHeader
	Domains []recordingHostInputDomain `json:"domains"`
}

type recordingHostInputLease struct {
	domainIndex    int
	owner          *transparentIngress
	cut            inputCheckpointCut
	lease          *tlsInputCheckpointLease
	facts          liveInputCheckpointFacts
	wireReadErrors []error
	root           *transparentIngress
	connect        *connectLiveInputOwner
	connectLease   *connectInputCheckpointLease
	connectFacts   *recordingConnectInputPrefix
}

func connectCutContainsOnlyHeader(h connectProtocolHandoff, ack connectInputPrefixAck, partition *connectReadErrorPartition) bool {
	empty := digest.Hash(nil)
	return h.ReadAheadBytes == 0 && h.ReadAheadSHA256 == empty &&
		ack.Input == (inputCheckpointPrefix{SHA256: empty}) &&
		ack.Combined == (inputCheckpointPrefix{Bytes: h.HeaderBytes, SHA256: h.HeaderSHA256}) &&
		partition != nil && partition.ChildCount == 0 && len(partition.Child) == 0 && partition.ChildTLS == nil
}

type recordingTerminalFlowKey struct{ nativeID, tunnelID string }

type recordingTerminalFlowRef struct {
	flowID   string
	firstSeq int64
}

// Closed sources share one view of first publications. Keep only the original
// transport and publication identities; request evidence is verified per owner.
type recordingTerminalFlows struct {
	connections map[string]bool
	byTransport map[recordingTerminalFlowKey][]recordingTerminalFlowRef
	budget      *recordingNativeHistoryBudget
}

func (f *recordingTerminalFlows) load(ctx context.Context, db *store.Store, workspace, bindingID string) error {
	if f.byTransport != nil {
		return nil
	}
	index := map[recordingTerminalFlowKey][]recordingTerminalFlowRef{}
	_, _, err := db.Snapshot(ctx, func(read context.Context) (any, error) {
		var cursor int64
		for {
			changes, next, more, err := db.NetworkFlowChanges(read, workspace, bindingID, cursor, 100)
			if err != nil {
				return nil, err
			}
			for _, change := range changes {
				var flow contracts.Flow
				if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
					return nil, err
				}
				facts := flow.TransportFacts
				if facts == nil || !f.connections[facts.NativeConnectionID] {
					continue
				}
				if err := f.budget.reserve(256 + len(flow.FlowID) + len(facts.NativeConnectionID) + len(facts.TunnelID)); err != nil {
					return nil, err
				}
				key := recordingTerminalFlowKey{facts.NativeConnectionID, facts.TunnelID}
				index[key] = append(index[key], recordingTerminalFlowRef{flow.FlowID, change.StartedSequence})
			}
			if !more {
				return nil, nil
			}
			cursor = next
		}
	})
	if err == nil {
		f.byTransport = index
	}
	return err
}

// One bounded diagnostic summary follows the same synchronous boundary as
// its verified pages. It carries only phase names, owner IDs and counters.
type recordingHostBoundaryTiming struct {
	phase, inventoryStage, nativeID, sourceID, domainKind, waitKind    string
	lastCompletedNativeID, inventoryNativeID                           string
	phaseStarted, inventoryStarted, domainStarted, waitStarted         time.Time
	phases, inventoryPhases                                            map[string]int64
	domainsTotal, domainsCompleted, inventoryTotal, inventoryCompleted int
	cleanupNs                                                          int64
	finishedAt                                                         time.Time
}

func recordingHostTiming(ctx context.Context) *recordingHostBoundaryTiming {
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	if pages == nil {
		return nil
	}
	return pages.boundary
}

func (t *recordingHostBoundaryTiming) setPhase(phase string) {
	if t == nil {
		return
	}
	now := time.Now()
	if t.phase != "" {
		t.phases[t.phase] += now.Sub(t.phaseStarted).Nanoseconds()
	}
	t.phase, t.phaseStarted = phase, now
}

func (t *recordingHostBoundaryTiming) setInventoryStage(stage string) {
	if t == nil {
		return
	}
	now := time.Now()
	if t.inventoryStage != "" {
		t.inventoryPhases[t.inventoryStage] += now.Sub(t.inventoryStarted).Nanoseconds()
	}
	t.inventoryStage, t.inventoryStarted, t.inventoryNativeID = stage, now, ""
	if stage != "complete" {
		t.inventoryTotal, t.inventoryCompleted = 0, 0
	}
}

func (t *recordingHostBoundaryTiming) setWait(kind string) {
	if t == nil {
		return
	}
	t.waitKind, t.waitStarted = kind, time.Now()
}

// The caller owns all returned leases, including on an error. Waiting here
// holds no binding admission, capture-entry lock or database transaction.
func (n *Netplane) prepareRecordingHostPrefix(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, cut hostCaptureCheckpointReceipt, history *recordingNativeHistoryBudget, allowStartRecut bool) (prefix recordingHostPrefix, leases []recordingHostInputLease, err error) {
	prefix = recordingHostPrefix{recordingHostPrefixHeader: recordingHostPrefixHeader{Contract: recordingHostPrefixContract, BindingID: binding.BindingID, Producer: cut}, Domains: []recordingHostInputDomain{}}
	timing := recordingHostTiming(ctx)
	timing.setPhase("native_inventory")
	native, err := n.hostRecordingSourceInventory(ctx, s, cut, history)
	if err != nil {
		return prefix, leases, err
	}
	terminalFlows := recordingTerminalFlows{connections: map[string]bool{}, budget: history}
	for _, source := range native {
		if source.Terminal != nil {
			terminalFlows.connections[source.ConnectionID] = true
		}
	}
	timing.setPhase("live_owner_inventory")
	live, err := n.liveCaptureInputInventory(s, binding)
	if err != nil {
		return prefix, leases, err
	}
	owners := map[string]*transparentIngress{}
	children := map[string]*transparentIngress{}
	knownNative := map[string]bool{}
	ingressPresent := map[string]bool{}
	for _, source := range native {
		knownNative[source.ConnectionID] = true
	}
	for _, ingress := range live {
		if ingress.Source.NativeConnectionID == "" || !knownNative[ingress.Source.NativeConnectionID] {
			return prefix, leases, errors.New("NETWORK_RECORDING_BUFFERED_INPUT_OWNER_UNRESOLVED")
		}
		ingressPresent[ingress.Source.NativeConnectionID] = true
		// Retirement unregisters the host owner before its bound connection
		// leaves the listener. The original native source still needs its full
		// finite-domain proof below; an absent pointer grants no empty prefix.
		for _, owner := range ingress.Owners {
			if owner.parentTunnelID != "" {
				if !knownNative[owner.nativeConnectionID] || children[owner.nativeConnectionID] != nil {
					return prefix, leases, errors.New("NETWORK_RECORDING_CONNECT_INPUT_DOMAIN_UNRESOLVED")
				}
				children[owner.nativeConnectionID] = owner
				continue
			}
			if !knownNative[owner.nativeConnectionID] || owners[owner.nativeConnectionID] != nil {
				return prefix, leases, errors.New("NETWORK_RECORDING_INPUT_OWNER_AMBIGUOUS")
			}
			owners[owner.nativeConnectionID] = owner
		}
	}
	timing.setPhase("domain_prefixes")
	if timing != nil {
		timing.domainsTotal = len(native)
	}
	for _, source := range native {
		if timing != nil {
			timing.nativeID, timing.sourceID = source.ConnectionID, ""
			timing.domainStarted = time.Now()
			timing.waitKind = ""
			switch {
			case source.ReservationTerminal != nil:
				timing.domainKind = "reservation_terminal"
			case source.PreCarrier != nil:
				timing.domainKind = "precarrier"
			case source.Current != nil && source.Current.emptyInputPrefix():
				timing.domainKind = "empty_current"
			case source.Current != nil && source.Terminal == nil:
				timing.domainKind = "current"
			default:
				timing.domainKind = "terminal"
			}
			if owner := owners[source.ConnectionID]; owner != nil {
				timing.sourceID = owner.id
			}
		}
		domain := recordingHostInputDomain{Native: source, Publications: []store.NetworkRequestPublication{}, EvidenceRefs: append([]string{}, source.EvidenceRefs...)}
		// Native-only and pre-cut terminal domains cannot inherit a live
		// CONNECT child. Active carriers validate the original child at the
		// live handoff, or in the same owner's joined composite receipt.
		if children[source.ConnectionID] != nil && (source.Current == nil || source.Terminal != nil || source.PreCarrier != nil || source.Current.emptyInputPrefix()) {
			return prefix, leases, errors.New("NETWORK_RECORDING_CONNECT_INPUT_DOMAIN_UNRESOLVED")
		}
		if source.ReservationTerminal != nil {
			if !verifyHostRecordingReservationTerminal(source, cut) || ingressPresent[source.ConnectionID] || owners[source.ConnectionID] != nil || children[source.ConnectionID] != nil {
				return prefix, leases, errors.New("NETWORK_RECORDING_RESERVATION_TERMINAL_CHANGED")
			}
			empty := inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}
			domain.Cut = inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: source.ConnectionID, Observed: empty, Sent: empty}
		} else if source.PreCarrier != nil || source.Current != nil && source.Current.emptyInputPrefix() {
			if owners[source.ConnectionID] != nil || source.Terminal != nil || source.PreCarrier == nil && source.Closed.EventID != "" || source.PreCarrier != nil && (source.Current != nil || source.Closed != source.PreCarrier.Closed || source.Connected.EventID != "") {
				return prefix, leases, errors.New("NETWORK_RECORDING_UNISSUED_INPUT_OWNER_CHANGED")
			}
			// The native-only proof supplies an empty prefix: either a joined
			// never-carried lifecycle or an active, gated original first read.
			// Neither creates wire/parser/publication authority.
			empty := inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}
			domain.Cut = inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: source.ConnectionID, Observed: empty, Sent: empty}
		} else if source.Current != nil && source.Terminal == nil {
			var input *recordingHostInputLease
			domain, input, err = n.prepareRecordingCurrentSource(ctx, s, binding, recording, cut, domain, owners[source.ConnectionID], children[source.ConnectionID], allowStartRecut)
			if input != nil {
				input.domainIndex = len(prefix.Domains)
				leases = append(leases, *input)
			}
		} else {
			err = n.prepareRecordingTerminalDomain(ctx, s, binding, recording, &domain, cut, &terminalFlows)
		}
		if err != nil {
			return prefix, leases, err
		}
		// A rules-head change cannot relabel the original admission. Cross-head
		// envelopes require their own full roster mapping and remain unresolved.
		for _, publication := range domain.Publications {
			if publication.Source.BindingID != binding.BindingID || publication.Source.NativeConnectionID != source.ConnectionID || publication.Source.TunnelID != domain.Cut.SourceID || !recordingDomainOwnsTunnel(domain, publication.Admission.DomainID) {
				return prefix, leases, errors.New("NETWORK_RECORDING_PUBLICATION_SOURCE_CHANGED")
			}
		}
		if domain.Connect != nil {
			complete, checkErr := verifyRecordingConnectDomain(s.WorkspaceID, binding, cut, domain)
			if checkErr != nil || !complete {
				return prefix, leases, errors.Join(checkErr, errors.New("NETWORK_RECORDING_CONNECT_PREFIX_UNCONFIRMED"))
			}
		}
		prefix.Domains = append(prefix.Domains, domain)
		if timing != nil {
			timing.domainsCompleted++
			timing.lastCompletedNativeID = source.ConnectionID
			timing.nativeID, timing.sourceID, timing.domainKind, timing.waitKind = "", "", "", ""
		}
	}
	return prefix, leases, nil
}

// A source absent from the held roster is not empty. Join its actual native
// terminal to the original host receipt, parser prefix and first publications.
func (n *Netplane) prepareRecordingTerminalDomain(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, domain *recordingHostInputDomain, producer hostCaptureCheckpointReceipt, flows *recordingTerminalFlows) error {
	sequence, err := n.DB.Seq(ctx)
	if err != nil {
		return err
	}
	through, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return err
	}
	owner, err := n.transportSourceBinding(ctx, s.WorkspaceID, binding, domain.Native.ConnectionID, "")
	if err != nil {
		return err
	}
	record, err := n.DB.NetworkTCPHostReceipt(ctx, s.WorkspaceID, owner.BindingID, domain.Native.ConnectionID, through)
	if err != nil {
		return err
	}
	if record == nil {
		return errors.New("NETWORK_RECORDING_TERMINAL_HOST_RECEIPT_MISSING")
	}
	host, err := n.recordingTerminalReceipt(ctx, s.WorkspaceID, domain.Native, *record)
	if err != nil {
		return err
	}
	if timing := recordingHostTiming(ctx); timing != nil {
		timing.sourceID = host.TunnelID
	}
	if host.BindingID != binding.BindingID {
		return errors.New("NETWORK_RECORDING_TERMINAL_WIRE_UNCONFIRMED")
	}
	scope, err := n.recordingPlanSourceScopeForTerminal(ctx, s, binding, recording, producer, *domain, host)
	if err != nil {
		return err
	}
	if scope != nil {
		domain.PlanSourceScope = scope
		// A source can retire on the host before the first cut and join its
		// native callbacks before the second. Preserve the same complete host
		// proof and publications when the terminal now proves that exact cut.
		if host.RetiredInput != nil && attachRecordingRetiredHost(s.WorkspaceID, binding, producer, domain, *record, host) == nil {
			return nil
		}
		domain.Cut = inputCheckpointCut{SourceID: host.TunnelID,
			Observed: inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientReadBytes, SHA256: domain.Native.Terminal.ClientObservedSHA256},
			Sent:     inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientSendCompletedBytes, SHA256: domain.Native.Terminal.ClientSendCompletedSHA256},
			HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
		domain.Terminal = host
		domain.EvidenceRefs = append(domain.EvidenceRefs, record.EvidenceRefs...)
		return nil
	}
	if host.Connect != nil {
		return errors.New("NETWORK_RECORDING_TERMINAL_WIRE_UNCONFIRMED")
	}
	if host.RetiredInput != nil {
		capture, owned, err := n.hostCaptureSourceForTransport(ctx, s.WorkspaceID, binding, nil, host.TunnelID, domain.Native.ConnectionID)
		if err != nil {
			return err
		}
		if !owned || capture != producer.CaptureID {
			return errors.New("NETWORK_RECORDING_RETIRED_SOURCE_ASSOCIATION_CHANGED")
		}
		return attachRecordingRetiredHost(s.WorkspaceID, binding, producer, domain, *record, host)
	}
	if host.FailedDial != nil {
		var refs []string
		domain.FailedDial, refs, err = n.recordingFailedDial(ctx, s.WorkspaceID, binding, host, domain.Native, producer, through)
		if err != nil {
			return err
		}
		domain.EvidenceRefs = append(domain.EvidenceRefs, refs...)
	}
	if domain.FailedDial == nil && !domain.Native.Terminal.hostWireMatches(host) {
		domain.TLSPreapplication, err = n.recordingTLSPreapplication(ctx, s.WorkspaceID, binding, host, domain.Native.Terminal, through)
		if err != nil {
			return err
		}
	}
	domain.Terminal = host
	domain.Cut = inputCheckpointCut{SourceID: host.TunnelID,
		Observed: inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientReadBytes, SHA256: domain.Native.Terminal.ClientObservedSHA256},
		Sent:     inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientSendCompletedBytes, SHA256: domain.Native.Terminal.ClientSendCompletedSHA256},
		HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
	domain.EvidenceRefs = append(domain.EvidenceRefs, record.EvidenceRefs...)
	if domain.FailedDial != nil {
		// The journal events and host retirement evidence already own these
		// receipts. Each cut records their identity without copying them.
		domain.FailedDialHostSHA256 = captureHash(host)
		domain.FailedDialNativeSHA256 = captureHash(domain.Native.Terminal)
		domain.Terminal = nil
		domain.Native.Terminal = nil
		return nil
	}
	if domain.TLSPreapplication != nil {
		domain.EvidenceRefs = append(domain.EvidenceRefs, domain.TLSPreapplication.TLSPreapplicationEvidenceRef)
		return nil
	}
	admitted, empty, confirmed := recordingTerminalRequestDomain(host, domain.Native.Terminal)
	if !confirmed {
		limit := through
		if recording.AfterSeq > 0 {
			limit = recording.AfterSeq
		}
		domain.PreWindowIngressRetiredSeq, err = n.recordingPreWindowIngress(ctx, s.WorkspaceID, binding, producer, *domain, host, limit)
		if err != nil {
			return err
		}
		if domain.PreWindowIngressRetiredSeq == 0 {
			return errors.New("NETWORK_RECORDING_TERMINAL_REQUEST_DOMAIN_UNCONFIRMED")
		}
	}
	if empty {
		return nil
	}
	if err := flows.load(ctx, n.DB, s.WorkspaceID, binding.BindingID); err != nil {
		return err
	}
	tunnels := []string{host.TunnelID}
	if domain.PreWindowIngressRetiredSeq > 0 {
		if child := host.connectProtocol(); child != nil {
			tunnels = append(tunnels, child.TunnelID)
		}
	}
	for _, tunnel := range tunnels {
		if err := n.appendRecordingTerminalPublications(ctx, s.WorkspaceID, domain, flows.byTransport, tunnel, admitted, confirmed); err != nil {
			return err
		}
	}
	return nil
}

func (n *Netplane) appendRecordingTerminalPublications(ctx context.Context, workspace string, domain *recordingHostInputDomain, flows map[recordingTerminalFlowKey][]recordingTerminalFlowRef, tunnel string, admitted int64, confirmed bool) error {
	byOrdinal := map[uint64]store.NetworkRequestPublication{}
	for _, flow := range flows[recordingTerminalFlowKey{domain.Native.ConnectionID, tunnel}] {
		source, err := n.DB.GetNetworkFlowSource(ctx, workspace, flow.flowID)
		if err != nil {
			return err
		}
		if source.Admission == nil || source.Admission.DomainID != tunnel || source.Admission.FlowID != flow.flowID || source.Admission.Ordinal == 0 || flow.firstSeq <= 0 {
			return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_MISSING")
		}
		if domain.PreWindowIngressRetiredSeq > 0 && flow.firstSeq >= domain.PreWindowIngressRetiredSeq {
			return errors.New("NETWORK_RECORDING_PRE_WINDOW_PUBLICATION_CHANGED")
		}
		publication := store.NetworkRequestPublication{Admission: *source.Admission, Source: source, FirstPublicationSeq: flow.firstSeq}
		if previous, exists := byOrdinal[source.Admission.Ordinal]; exists && !reflect.DeepEqual(previous, publication) {
			return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_CHANGED")
		}
		byOrdinal[source.Admission.Ordinal] = publication
	}
	if confirmed && int64(len(byOrdinal)) != admitted {
		return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_INCOMPLETE")
	}
	for ordinal := uint64(1); ordinal <= uint64(len(byOrdinal)); ordinal++ {
		publication, ok := byOrdinal[ordinal]
		if !ok {
			return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_INCOMPLETE")
		}
		domain.Publications = append(domain.Publications, publication)
	}
	return nil
}

// A transport gap on a joined, retired source is historical at recording
// start. Prove the original ingress fence without claiming its bytes arrived
// or calling an unfinished request complete. A stop cannot introduce a new
// historical exclusion for a source that retired inside the window.
func (n *Netplane) recordingPreWindowIngress(ctx context.Context, workspace string, binding contracts.Binding, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, host *tcpHostReceipt, limit int64) (int64, error) {
	native := domain.Native
	if native.Terminal == nil || !native.Terminal.CallbacksJoined || native.Terminal.LostEvents ||
		native.Current != nil || native.Closed.EventID == "" || native.Closed.Sequence > producer.HistoryThrough ||
		host == nil || !host.MatchesBinding(workspace, binding) || host.NativeConnectionID != native.ConnectionID ||
		host.Connect != nil || host.CloseError != "" {
		return 0, nil
	}
	if host.Protocol != "tls" && !host.closedCONNECTBeforeRecording() {
		return 0, nil
	}
	rows, err := n.DB.NetworkNativeSourceAndRoots(ctx, workspace, binding.BindingID, native.ConnectionID)
	if err != nil {
		return 0, err
	}
	var sourceID string
	for _, row := range rows {
		if row.SourceKind != store.NetworkSourceIngress {
			continue
		}
		if sourceID != "" || row.State != "retired" || row.TunnelID != host.TunnelID ||
			row.CaptureID != producer.CaptureID || row.SourceGeneration != producer.Generation ||
			row.SourceBindingID != binding.BindingID || row.SourceRulesGeneration != binding.Revision ||
			row.SessionID != binding.SessionID || row.DeviceID != binding.DeviceID || row.AttemptID != binding.AttemptID {
			return 0, nil
		}
		sourceID = row.SourceID
	}
	if sourceID == "" {
		return 0, nil
	}
	sequence, err := n.DB.NetworkIngressRetiredSequence(ctx, workspace, sourceID)
	if err != nil || sequence > limit {
		return 0, err
	}
	return sequence, nil
}

func recordingTerminalRequestDomain(host *tcpHostReceipt, native *hostCaptureTCPTerminal) (admitted int64, empty, confirmed bool) {
	if !native.hostDeliveredPrefixMatches(host) {
		return 0, false, false
	}
	if prefix, noRequests := recordingTerminalRequestPrefix(host); prefix != nil || noRequests {
		if prefix == nil {
			return 0, true, true
		}
		return prefix.AdmittedRequests, false, true
	}
	if prefix := host.http2RequestPrefixForRecordingTerminal(); prefix != nil {
		return prefix.http1Requests + prefix.AdmittedRequestStreams, false, true
	}
	return 0, false, false
}

func recordingTerminalRequestPrefix(host *tcpHostReceipt) (*http1RequestPrefixFacts, bool) {
	if prefix := host.http1RequestPrefix(); prefix != nil {
		return prefix, false
	}
	if prefix := host.http1RequestPrefixForHostTerminal(); prefix != nil {
		return prefix, false
	}
	// The original joined native terminal and hostWireMatches must be checked
	// by the caller. This predicate adds the complete empty application domain;
	// it never derives emptiness from the number of published Flows alone.
	empty := host.tlsHostTerminalHasNoRequests() ||
		host.emptyTLSFieldsPresent && host.Protocol == "tls" && host.TLSHandshakeComplete && host.TLSRecordBoundaries &&
			!host.Cancelled && host.Terminal == "" && host.CloseError == "" && host.DecodedRequests == 0 &&
			host.Wire.ReadEOF && host.Wire.ReadError == "" && host.emptyTLSApplicationDomain()
	return nil, empty
}

type recordingHostWireObservation struct {
	wire       *vpntunnel.TCPStreamFacts
	readErrors []error
	tlsOwner   *tlsInputCheckpoint
	httpOwner  *retiringTunnelHTTPConn
	closed     bool
}

// The reader publishes the wire counters and the error objects under owner.mu.
// Take them together so validation never compares two different reads.
func (owner *transparentIngress) recordingWireObservationLocked() recordingHostWireObservation {
	return recordingHostWireObservation{
		wire: owner.wire.Snapshot(), readErrors: append([]error(nil), owner.wireReadErrors...),
		tlsOwner: owner.liveTLS, httpOwner: owner.liveHTTP, closed: owner.closed,
	}
}

// Join this physical source's original wire error objects with the same live
// plain HTTP/1 owner. String equality only binds the cumulative observer and
// error inventory; protocol ownership is proved by errors.Is, never by text.
func validateRecordingHostWireReadErrors(owner *transparentIngress, observed recordingHostWireObservation) error {
	readErrors := observed.readErrors
	tlsOwner, httpOwner, closed := observed.tlsOwner, observed.httpOwner, observed.closed
	var errorText string
	if err := errors.Join(readErrors...); err != nil {
		errorText = err.Error()
	}
	if errorText != observed.wire.ReadError {
		return errors.New("NETWORK_RECORDING_WIRE_ERROR_INVENTORY_CHANGED")
	}
	if len(readErrors) == 0 {
		return nil
	}
	if owner.parentTunnelID != "" || httpOwner == nil || closed || owner.ctx.Err() != nil ||
		owner.protocol == "http" && tlsOwner != nil || owner.protocol == "tls" && tlsOwner == nil || owner.protocol != "http" && owner.protocol != "tls" {
		return errors.New("NETWORK_RECORDING_WIRE_ERROR_OWNER_UNAVAILABLE")
	}
	httpOwner.mu.Lock()
	transferred := httpOwner.connectLive
	actualTLS := tlsCheckpointOwner(httpOwner.Conn)
	httpOwner.mu.Unlock()
	if actualTLS != tlsOwner || tlsOwner != nil && tlsOwner.sourceID != owner.id {
		return errors.New("NETWORK_RECORDING_TLS_HTTP1_OWNER_CHANGED")
	}
	if transferred != nil {
		if transferred.parent != owner {
			return errors.New("NETWORK_RECORDING_CONNECT_OWNER_CHANGED")
		}
		if _, _, err := transferred.checkpointReadOwners(readErrors); err != nil {
			return err
		}
	} else if err := httpOwner.checkpointHTTP1WireReadErrors(readErrors); err != nil {
		return err
	}
	currentTLS, currentHTTP, currentClosed := owner.liveInputOwners()
	if currentTLS != tlsOwner || currentHTTP != httpOwner || currentClosed || owner.ctx.Err() != nil {
		return errors.New("NETWORK_RECORDING_WIRE_ERROR_OWNER_CHANGED")
	}
	return nil
}

// HTTP/2 response and control frames may arrive after the request cut. The
// physical wire no longer needs to equal the cut when the original request
// frontier remains an exact prefix and the parser-level revalidation below
// proves that no request stream or request byte changed. Other protocols keep
// the stricter byte-for-byte frontier check.
func recordingLiveHTTP2WireExtendsCut(input recordingHostInputLease, wire *vpntunnel.TCPStreamFacts) bool {
	cut := input.cut.HostWire
	if input.connect != nil || input.connectFacts != nil || input.facts.HTTP2 == nil ||
		input.facts.HTTP2.Client != cut || wire == nil || !wire.Valid(tcpHostStreamProducer) ||
		wire.Offset != 0 || cut.Bytes < 0 || wire.ReadBytes < cut.Bytes ||
		int64(len(wire.Prefix)) < cut.Bytes {
		return false
	}
	return digest.Hash(wire.Prefix[:cut.Bytes]) == cut.SHA256
}

func (input recordingHostInputLease) physicalOwner() *transparentIngress {
	if input.root != nil {
		return input.root
	}
	return input.owner
}

func revalidateRecordingLiveHostInput(ctx context.Context, input recordingHostInputLease) error {
	root := input.physicalOwner()
	root.mu.Lock()
	observed := root.recordingWireObservationLocked()
	root.mu.Unlock()
	wire := observed.wire
	physicalCut := input.cut
	if input.connectFacts != nil {
		physicalCut.HostWire = input.connectFacts.Input.Combined
	}
	if (wire.ReadBytes != physicalCut.HostWire.Bytes || wire.ReadSHA256 != physicalCut.HostWire.SHA256) &&
		!recordingLiveHTTP2WireExtendsCut(input, wire) {
		return errors.New("NETWORK_RECORDING_HOST_WIRE_FRONTIER_CHANGED")
	}
	if err := validateRecordingHostWireReadErrors(root, observed); err != nil {
		return err
	}
	readErrors := observed.readErrors
	if len(readErrors) != len(input.wireReadErrors) {
		return errors.New("NETWORK_RECORDING_WIRE_ERROR_INVENTORY_CHANGED")
	}
	for i, e := range readErrors {
		if e != input.wireReadErrors[i] {
			return errors.New("NETWORK_RECORDING_WIRE_ERROR_INVENTORY_CHANGED")
		}
	}
	if input.connect != nil {
		owner, err := recordingConnectOwners(root, input.owner)
		if err != nil || owner != input.connect {
			return errors.Join(err, errors.New("NETWORK_RECORDING_CONNECT_OWNER_CHANGED"))
		}
		header, partition, err := owner.checkpointReadOwners(readErrors)
		if err != nil {
			return err
		}
		ack, err := input.connectLease.snapshot()
		if err != nil {
			return err
		}
		saved := input.connectFacts
		if !reflect.DeepEqual(ack.ReadQualification, saved.Input.ReadQualification) || !reflect.DeepEqual(partition, saved.ReadPartition) || !reflect.DeepEqual(header.Admissions, saved.HeaderAdmissions) || ack.Input != saved.Input.Input || ack.Combined != saved.Input.Combined || ack.CheckpointID != saved.Input.CheckpointID || ack.ParentTunnelID != saved.ParentTunnelID || ack.TunnelID != saved.TunnelID {
			return errors.New("NETWORK_RECORDING_CONNECT_FRONTIER_CHANGED")
		}
		if saved.EmptyChildWire {
			if !connectCutContainsOnlyHeader(owner.handoff, ack, partition) {
				return errors.New("NETWORK_RECORDING_CONNECT_FRONTIER_CHANGED")
			}
			return nil
		}
	}
	facts, err := input.owner.revalidateRecordingInputCheckpoint(ctx, input.cut, input.lease)
	if err != nil {
		return err
	}
	if (facts.TLS == nil) != (input.facts.TLS == nil) || facts.TLS != nil && !sameTLSInputFrontier(*facts.TLS, *input.facts.TLS) {
		return errors.New("NETWORK_RECORDING_TLS_FRONTIER_CHANGED")
	}
	if input.connect != nil {
		if !reflect.DeepEqual(facts.Plaintext, input.facts.Plaintext) {
			return errors.New("NETWORK_RECORDING_CONNECT_PLAINTEXT_CONTINUATION_CHANGED")
		}
	}
	if !reflect.DeepEqual(facts.Admissions, input.facts.Admissions) || facts.DomainID != input.facts.DomainID || !reflect.DeepEqual(facts.HTTP2Unstarted, input.facts.HTTP2Unstarted) || !reflect.DeepEqual(facts.HTTP2, input.facts.HTTP2) {
		return errors.New("NETWORK_RECORDING_HOST_ADMISSION_FRONTIER_CHANGED")
	}
	return nil
}

func (input recordingHostInputLease) releaseCut() {
	// Keep the child input gate until TLS's own gate has been released. Any
	// pending original Read resumes through the same buffer and ticket once.
	if input.lease != nil {
		input.lease.releaseCut()
	}
	if input.connectLease != nil {
		input.connectLease.releaseCut()
	}
}

func recordingDomainOwnsTunnel(domain recordingHostInputDomain, id string) bool {
	if id == domain.Cut.SourceID || domain.Connect != nil && id == domain.Connect.TunnelID {
		return true
	}
	if scope := domain.PlanSourceScope; scope != nil &&
		(id != "" && id == scope.ParentTunnelID || id != "" && id == scope.TunnelID) {
		return true
	}
	if domain.PreWindowIngressRetiredSeq > 0 && domain.Terminal != nil {
		if child := domain.Terminal.connectProtocol(); child != nil && id == child.TunnelID {
			return true
		}
	}
	p := recordingRetiredInput(domain)
	return p != nil && p.Connect != nil && id == p.Connect.TunnelID
}

func recordingConnectOwners(root, child *transparentIngress) (*connectLiveInputOwner, error) {
	invalid := errors.New("NETWORK_RECORDING_CONNECT_INPUT_DOMAIN_UNRESOLVED")
	if root == nil || child == nil {
		return nil, invalid
	}
	root.mu.Lock()
	rootHTTP, rootTLS, rootClosed := root.liveHTTP, root.liveTLS, root.closed
	root.mu.Unlock()
	child.mu.Lock()
	channel, childClosed := child.connectChannel, child.closed
	child.mu.Unlock()
	if root.parentTunnelID != "" || child.parentTunnelID != root.id || root.c != child.c || root.nativeConnectionID != child.nativeConnectionID || root.protocol != "http" || root.wire == nil || child.wire != nil || rootHTTP == nil || rootTLS != nil || rootClosed || childClosed || root.ctx.Err() != nil || child.ctx.Err() != nil || channel == nil || channel.owner == nil {
		return nil, invalid
	}
	owner := channel.owner
	if owner.parent != root || owner.child != child || owner.http != rootHTTP || owner.input == nil || owner.physical != newOpaqueCapture(root).identity || owner.physical.NativeConnectionID != root.nativeConnectionID || owner.physical.TunnelID != root.id {
		return nil, invalid
	}
	return owner, nil
}

func prepareRecordingConnectPrefix(ctx context.Context, root, child *transparentIngress, domain *recordingHostInputDomain, readErrors []error) (owned recordingHostInputLease, err error) {
	owned = recordingHostInputLease{owner: child, root: root, wireReadErrors: readErrors}
	owner, err := recordingConnectOwners(root, child)
	if err != nil {
		return owned, err
	}
	owned.connect = owner
	header, partition, err := owner.checkpointReadOwners(readErrors)
	if err != nil {
		return owned, err
	}
	timing := recordingHostTiming(ctx)
	timing.setWait("connect_input_checkpoint")
	owned.connectLease, err = owner.input.armCheckpoint(ctx, domain.Cut.CheckpointID, root.id, child.id, domain.Cut.HostWire, partition)
	if err != nil {
		return owned, err
	}
	ack, err := owned.connectLease.snapshot()
	if err != nil {
		return owned, err
	}
	childCut := inputCheckpointCut{CheckpointID: domain.Cut.CheckpointID, SourceID: child.id, Observed: ack.Input, Sent: ack.Input, HostWire: ack.Input}
	owned.cut = childCut
	proof := &recordingConnectInputPrefix{ReadPartition: partition, Contract: "go_connect_composite_input_prefix_v3", PhysicalSource: owner.physical, ParentTunnelID: root.id, TunnelID: child.id, Authority: owner.authority, Status: owner.status, Handoff: owner.handoff, HeaderAdmissions: header.Admissions, Input: ack, Cut: childCut}
	// If the physical cut ends at the CONNECT header, the held child gate
	// proves no application input reached the child. Its parser may start
	// after release and does not supply evidence for this cut.
	proof.EmptyChildWire = connectCutContainsOnlyHeader(owner.handoff, ack, partition)
	if !proof.EmptyChildWire {
		timing.setWait("connect_child_parser_checkpoint")
		facts, lease, err := child.recordingInputCheckpoint(ctx, childCut)
		owned.lease, owned.facts = lease, facts
		if err != nil {
			return owned, err
		}
		proof.Live = &facts
		proof.Input, err = owned.connectLease.snapshot()
		if err != nil {
			return owned, err
		}
	}
	timing.setWait("connect_header_publications")
	headerPubs, err := awaitInputCheckpointPublications(ctx, header)
	if err != nil {
		return owned, err
	}
	domain.Publications = headerPubs
	if proof.Live != nil {
		timing.setWait("connect_child_publications")
		childPubs, err := awaitInputCheckpointPublications(ctx, *proof.Live)
		if err != nil {
			return owned, err
		}
		domain.Publications = append(domain.Publications, childPubs...)
	}
	timing.setWait("")
	owned.connectFacts = proof
	domain.Connect = proof
	return owned, nil
}

// Recheck current owner facts under the exact source lock before the ordinary
// binding admission fence. These guards also execute in the boundary commit.
func (n *Netplane) recordingHostSourceGuards(ctx context.Context, s Session, binding contracts.Binding, cut hostCaptureCheckpointReceipt) ([]store.Doc, error) {
	r, err := n.hostCaptureCheckpointRecordLocked(ctx, s)
	if err != nil {
		return nil, err
	}
	if r.Pending != "" || r.SourceOperationID != cut.SourceOperationID || r.Registry != cut.Registry || r.Component.Identity != cut.BuildIdentity {
		return nil, errors.New("NETWORK_RECORDING_CAPTURE_OWNER_CHANGED")
	}
	_, revision, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	_, leaseRevision, err := n.hostCaptureLease(ctx, r)
	if err != nil {
		return nil, err
	}
	var device contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return nil, err
	}
	var attempt contracts.Attempt
	_, err = n.DB.GetInWorkspace(ctx, "attempt", binding.AttemptID, s.WorkspaceID, &attempt)
	if err != nil {
		return nil, err
	}
	var hold contracts.Hold
	if _, err = n.DB.Get(ctx, "hold", attempt.HoldID, &hold); err != nil {
		return nil, err
	}
	sessionMatches := device.SessionID == attempt.SessionIDAtStart
	successorGuard := store.Doc{}
	if !sessionMatches && device.SessionID != "" && attempt.SessionIDAtStart != "" {
		head, successorErr := n.DB.NativeSessionSuccessor(ctx, s.WorkspaceID, device.DeviceID, attempt.AttemptID, attempt.SessionIDAtStart, device.SessionID)
		if successorErr != nil {
			return nil, errors.New("NETWORK_RECORDING_TRANSPORT_SUCCESSOR_UNPROVEN")
		}
		var currentHead store.NativeSessionSuccessorHead
		headRevision, successorErr := n.DB.GetInWorkspace(ctx, "native_session_successor", store.NativeSessionSuccessorHeadID(device.DeviceID, attempt.AttemptID), s.WorkspaceID, &currentHead)
		if successorErr != nil || !reflect.DeepEqual(currentHead, head) {
			return nil, errors.Join(successorErr, errors.New("NETWORK_RECORDING_TRANSPORT_SUCCESSOR_CHANGED"))
		}
		sessionMatches = true
		successorGuard = store.Doc{Kind: "native_session_successor", ID: store.NativeSessionSuccessorHeadID(device.DeviceID, attempt.AttemptID), Workspace: s.WorkspaceID, Expected: &headRevision, ReadOnly: true}
	}
	if device.Fenced || device.DeviceID != attempt.DeviceID || attempt.Lifecycle != "running" || device.Epoch != attempt.EpochAtStart || hold.SessionID != device.SessionID || device.HoldID != hold.HoldID || hold.State != "active" || hold.WorkspaceID != s.WorkspaceID || hold.DeviceID != s.DeviceID || hold.OwnerKind != "run" || hold.OwnerID != attempt.RunID || hold.Epoch != device.Epoch || device.PreparationID == "" {
		return nil, errors.New("NETWORK_RECORDING_DEVICE_OWNER_CHANGED")
	}
	if !sessionMatches {
		return nil, errors.New("NETWORK_RECORDING_TRANSPORT_SUCCESSOR_UNPROVEN")
	}
	_, preparationGuards, err := n.captureNativeSource(ctx, s.WorkspaceID, device)
	if err != nil {
		return nil, err
	}
	guards := []store.Doc{
		{Kind: "host_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true},
		{Kind: "host_capture_lease", ID: r.ID, Workspace: s.WorkspaceID, Expected: &leaseRevision, ReadOnly: true},
		// A screenshot or other evidence can be attached during this cut.
		// The original attempt must still own the exact input and network scope.
		attemptNetworkOwnerGuard(s.WorkspaceID, attempt, binding),
		store.DeviceBindingGuard(device),
		{Kind: "hold", ID: hold.HoldID, Workspace: s.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current contracts.Hold
			if contracts.DecodeJSON(raw, &current) != nil || current.HoldID != hold.HoldID || current.WorkspaceID != hold.WorkspaceID || current.DeviceID != hold.DeviceID || current.State != "active" || current.OwnerKind != hold.OwnerKind || current.OwnerID != hold.OwnerID || current.Epoch != hold.Epoch || current.SessionID != hold.SessionID {
				return errors.New("NETWORK_RECORDING_HOLD_OWNER_CHANGED")
			}
			if current.ExpiresAt != "" {
				expires, parseErr := time.Parse(time.RFC3339Nano, current.ExpiresAt)
				if parseErr != nil || !time.Now().Before(expires) {
					return errors.New("NETWORK_RECORDING_HOLD_EXPIRED")
				}
			}
			return nil
		}},
		{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current Session
			if contracts.DecodeJSON(raw, &current) != nil || !sameSessionControl(current, s) {
				return errors.New("NETWORK_RECORDING_SESSION_OWNER_CHANGED")
			}
			return nil
		}},
	}
	if successorGuard.ID != "" {
		guards = append(guards, successorGuard)
	}
	return append(guards, preparationGuards...), nil
}

func recordingHostPublications(prefix recordingHostPrefix) ([]store.NetworkRequestPublication, []string) {
	publications := []store.NetworkRequestPublication{}
	refs := append([]string{}, prefix.Producer.EvidenceRefs...)
	for _, domain := range prefix.Domains {
		publications = append(publications, domain.Publications...)
		refs = append(refs, domain.EvidenceRefs...)
	}
	sort.Strings(refs)
	return publications, slices.Compact(refs)
}

// Poll only the existing native checkpoint's settling state. No input, begin,
// or writer operation is retried; its bounded native timer owns gate expiry.
func (n *Netplane) awaitRecordingHostProducer(ctx context.Context, s Session, checkpointID string) (hostCaptureCheckpointReceipt, error) {
	for {
		// The receipt reader already observes the exact native checkpoint and
		// validates its owner. Reuse that observation rather than spawning a
		// second status client inside the producer's bounded hold.
		receipt, err := n.readHostCaptureCheckpointReceipt(ctx, s, checkpointID, nil)
		if err == nil {
			return receipt, nil
		}
		if !errors.Is(err, errHostCaptureCheckpointProducerIncomplete) || receipt.CurrentStatus.Checkpoint == nil || receipt.CurrentStatus.Checkpoint.CheckpointState != "settling" {
			return receipt, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return hostCaptureCheckpointReceipt{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func recordingHostReceiptHash(receipt store.NetworkRecordingBoundaryReceipt) (string, error) {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return "", err
	}
	return digest.Hash(raw), nil
}

type recordingHostBoundaryRelease struct {
	RetiredInputs     []store.NetworkTransportEvidenceRecord `json:"retiredInputs,omitempty"`
	DrainingStopReads map[string]hostCaptureTCPEventRef      `json:"drainingStopReads,omitempty"`
	HTTP1Reads        []recordingHTTP1ReadContinuation       `json:"http1ReadContinuations,omitempty"`
	Contract          string                                 `json:"contract"`
	Phase             string                                 `json:"phase"`
	PrefixEvidenceID  string                                 `json:"prefixEvidenceId"`
	Boundary          store.NetworkRecordingBoundaryReceipt  `json:"boundary"`
	BoundarySHA256    string                                 `json:"boundarySha256"`
	Released          hostCaptureCheckpointReceipt           `json:"released"`
}

// Native hold, TLS/parser acknowledgments and the original publication tickets
// remain accountable across commit. A closed owner must prove the same cut with
// its joined receipt. Release is separately durable:
// an expired/cancelled/unknown gate can never turn this into a positive proof.
func (n *Netplane) checkpointHostAttemptRecording(ctx context.Context, workspace, bindingID, phase string, recording store.NetworkRecordingDocument, revision *int64) (store.NetworkRecordingBoundaryReceipt, bool, error) {
	result, handled, err := n.checkpointHostAttemptRecordingOnce(ctx, workspace, bindingID, phase, recording, revision, phase == "start")
	var retiring *recordingStartRetirement
	if !errors.As(err, &retiring) || !retiring.released {
		return result, handled, err
	}
	// A start has no published boundary yet. Let the original source finish
	// outside the native hold, then take one new cut under the same operation.
	wait, cancel := context.WithTimeout(ctx, recordingHostCheckpointDuration)
	defer cancel()
	select {
	case <-wait.Done():
		return result, handled, errors.Join(err, wait.Err())
	case <-retiring.done:
	}
	result, stillHostCapture, recutErr := n.checkpointHostAttemptRecordingOnce(ctx, workspace, bindingID, phase, recording, revision, false)
	if recutErr == nil && !stillHostCapture {
		recutErr = errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	return result, true, recutErr
}

const recordingStartRetirementCancelReason = "recording start requires original source retirement"

func (n *Netplane) checkpointHostAttemptRecordingOnce(ctx context.Context, workspace, bindingID, phase string, recording store.NetworkRecordingDocument, revision *int64, allowStartRecut bool) (result store.NetworkRecordingBoundaryReceipt, handled bool, err error) {
	binding, _, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return result, false, err
	}
	info := binding.Info
	binding.admission.Unlock()
	s, err := captureCurrentSession(ctx, n, workspace, info.SessionID)
	if err != nil || !isHostCapture(s) {
		return result, false, err
	}
	handled = true
	if err := n.ConfirmPendingCaptureHandoff(ctx, workspace, s.DeviceID, info.AttemptID); err != nil {
		return result, true, errors.Join(errors.New("NETWORK_RECORDING_TRANSPORT_SUCCESSOR_UNPROVEN"), err)
	}
	checkpointID := store.ID("checkpoint")
	// Bind and warm this operation's immutable journal pages before opening
	// the native gate. The same cache serves cut verification and inventory;
	// new pages published after preflight are still verified at the cut.
	timing := &recordingHostBoundaryTiming{phases: map[string]int64{}, inventoryPhases: map[string]int64{}}
	terminalReceipts := &recordingTerminalReceipts{binding: info, pool: n.captureMemory, workspace: workspace}
	defer terminalReceipts.close()
	pages := &hostCaptureReceiptPages{pool: n.captureMemory, workspace: workspace, captureID: s.Capture.Facts.HostCaptureID, checkpointID: checkpointID, pages: map[string]hostCaptureReceiptPage{}, boundary: timing, terminalReceipts: terminalReceipts}
	ctx = context.WithValue(ctx, hostCaptureReceiptPagesKey{}, pages)
	defer pages.close()
	preflightStarted := time.Now()
	budgets := iossimcapture.CheckpointBudgets{HeldBytes: uint64(n.captureMemory.workspaceLimit), Sources: recordingCheckpointHeldSourceLimit, DurationNanos: uint64(recordingHostCheckpointDuration)}
	begin, err := n.beginHostCaptureCheckpoint(ctx, s, checkpointID, budgets)
	if err != nil {
		return result, true, err
	}
	if begin.Outcome != "completed" {
		return result, true, errors.New("NETWORK_RECORDING_CHECKPOINT_BEGIN_UNCONFIRMED")
	}
	preflightNs, preflightPages := time.Since(preflightStarted).Nanoseconds(), pages.uniquePages
	// Historical journal catch-up and page decoding precede native gate admission.
	// Bound local held work separately; the native deadline and
	// the current-hold and release checks still enforce the actual source window.
	ctx, sourceReads := store.WithNetworkBindingSourceReadReuse(ctx, workspace,
		func(size int) bool { return n.captureMemory.acquire(workspace, size) },
		func(size int) { n.captureMemory.release(workspace, size) })
	defer sourceReads.Close()
	holdCtx, stopHold := context.WithTimeoutCause(ctx, recordingHostCheckpointDuration, errRecordingHostCheckpointDeadline)
	defer stopHold()
	started := time.Now()
	timing.setPhase("producer_receipt")
	// Summarize after deferred cleanup, before cancelling the held context
	// and releasing the shared page charge.
	defer func() {
		now := timing.finishedAt
		timing.phases[timing.phase] += now.Sub(timing.phaseStarted).Nanoseconds()
		if timing.inventoryStage != "" && timing.inventoryStage != "complete" {
			timing.inventoryPhases[timing.inventoryStage] += now.Sub(timing.inventoryStarted).Nanoseconds()
		}
		domainNs, waitNs := int64(0), int64(0)
		if timing.nativeID != "" {
			domainNs = now.Sub(timing.domainStarted).Nanoseconds()
		}
		if timing.waitKind != "" {
			waitNs = now.Sub(timing.waitStarted).Nanoseconds()
		}
		slog.Info("Host recording boundary timing", "captureId", pages.captureID, "checkpointId", checkpointID, "bindingId", bindingID, "boundaryPhase", phase,
			"beginElapsedNs", preflightNs, "preflightPages", preflightPages,
			"stage", timing.phase, "failed", err != nil, "elapsedNs", time.Since(started).Nanoseconds(), "workElapsedNs", now.Sub(started).Nanoseconds(), "phaseNs", timing.phases,
			"inventoryStage", timing.inventoryStage, "inventoryPhaseNs", timing.inventoryPhases, "inventoryCurrentNativeId", timing.inventoryNativeID, "inventoryTotal", timing.inventoryTotal, "inventoryCompleted", timing.inventoryCompleted,
			"domainsTotal", timing.domainsTotal, "domainsCompleted", timing.domainsCompleted, "currentNativeId", timing.nativeID, "currentSourceId", timing.sourceID, "domainKind", timing.domainKind, "domainElapsedNs", domainNs,
			"lastCompletedNativeId", timing.lastCompletedNativeID, "waitKind", timing.waitKind, "waitElapsedNs", waitNs, "cleanupNs", timing.cleanupNs,
			"uniquePages", pages.uniquePages, "eventLoads", pages.eventLoads, "pageReuseHits", pages.hits, "pageEvictions", pages.evictions, "retainedBytes", pages.charge, "pageReadNs", pages.readNs, "pageDecodeNs", pages.decodeNs, "sourceRowReads", sourceReads.Stats(),
			"lifecyclePageProofReuse", pages.lifecycleProofHits, "historyProofPages", pages.historyProofPages,
			"terminalPreflightReceipts", len(terminalReceipts.prepared), "terminalPreflightHits", terminalReceipts.hits)
	}()
	var leases []recordingHostInputLease
	retiredInputs := map[string]store.NetworkTransportEvidenceRecord{}
	readContinuations := map[string]recordingHTTP1ReadContinuation{}
	drainingInputs := map[string]recordingHostInputLease{}
	releaseDispatched := false
	defer func() {
		cleanupStarted := time.Now()
		timing.finishedAt = cleanupStarted
		defer func() { timing.cleanupNs = time.Since(cleanupStarted).Nanoseconds() }()
		if !releaseDispatched && errors.Is(err, context.DeadlineExceeded) && context.Cause(holdCtx) == errRecordingHostCheckpointDeadline {
			err = fmt.Errorf("%w: %w", errRecordingHostCheckpointDeadline, err)
		}
		for _, input := range leases {
			input.releaseCut()
		}
		if !releaseDispatched {
			cleanup, cancel := capturePersistence(ctx)
			defer cancel()
			reason := "recording boundary was not released"
			var retiring *recordingStartRetirement
			if errors.As(err, &retiring) {
				reason = recordingStartRetirementCancelReason
			}
			cancelled, cancelErr := n.cancelHostCaptureCheckpoint(cleanup, s, checkpointID, reason)
			if retiring != nil && cancelErr == nil && cancelled.Outcome == "completed" && cancelled.Result != nil {
				status := cancelled.Result.Checkpoint
				retiring.released = status != nil && status.CheckpointID == checkpointID &&
					status.CheckpointState == "incomplete" && status.FailureReason == "CHECKPOINT_CANCELLED:"+reason &&
					status.ReleaseState == "released" && status.HeldBytes == 0 && status.HeldSources == 0 && status.HostCommitReceiptSHA256 == ""
			}
			err = errors.Join(err, cancelErr)
		}
	}()
	cut, err := n.awaitRecordingHostProducer(holdCtx, s, checkpointID)
	if err != nil {
		return result, true, err
	}
	pages.releaseHistoryPrefix()
	history := n.recordingNativeHistory(holdCtx, workspace)
	defer history.close()
	prefix, owned, err := n.prepareRecordingHostPrefix(holdCtx, s, info, recording, cut, &history, allowStartRecut)
	leases = owned
	if err != nil {
		return result, true, err
	}
	if err = n.verifyRecordingResetExclusions(holdCtx, workspace, recording, prefix); err != nil {
		return result, true, err
	}
	// Release verification still checks the original cut. Keep its immutable
	// pages cached until then, and evict them if prefix output needs the space.
	// The row cache is scratch for assembling the domain inventory. The
	// remaining live-owner checks still read and validate their current rows.
	sourceReads.Close()
	timing.setPhase("prefix_publication")
	prefix.Phase, prefix.RecordingID = phase, recording.RecordingID
	item, releasePrefix, err := n.publishRecordingHostPrefix(holdCtx, workspace, prefix)
	if err != nil {
		return result, true, err
	}
	defer releasePrefix()
	publications, refs := recordingHostPublications(prefix)
	refs = append(refs, item.EvidenceID)
	proof := store.NetworkRecordingBoundaryProof{Contract: store.RecordingBoundaryContract, Phase: phase, CheckpointID: checkpointID,
		WorkspaceID: workspace, RecordingID: recording.RecordingID, BindingID: bindingID, AttemptID: info.AttemptID, SessionID: s.SessionID,
		SourceEvidenceRefs: refs, Publications: publications}
	boundary := store.NetworkRecordingBoundary{Phase: phase, CheckpointID: checkpointID, Recording: recording, Expected: revision,
		SourceEvidenceRefs: refs, Publications: publications}
	// Read actual native hold after publication waits; the earlier held copy
	// is insufficient if its bounded timer has since released the producer.
	timing.setPhase("same_cut_receipt")
	if err = n.revalidateHostCaptureCheckpointHold(holdCtx, s, cut); err != nil {
		return result, true, errors.Join(err, errors.New("NETWORK_RECORDING_NATIVE_HOLD_CHANGED"))
	}
	timing.setPhase("input_revalidation")
	if err = n.revalidateRecordingHostInputs(holdCtx, info, recording, prefix, leases, retiredInputs, readContinuations, drainingInputs, allowStartRecut); err != nil {
		return result, true, err
	}
	timing.setPhase("source_guards")
	unlock := n.lockHostCapture(cut.CaptureID)
	guards, guardErr := n.recordingHostSourceGuards(holdCtx, s, info, cut)
	if guardErr == nil {
		var releaseBoundary func()
		timing.setPhase("boundary_commit")
		result, releaseBoundary, err = n.commitAttemptRecordingCheckpoint(holdCtx, workspace, boundary, proof, guards)
		if releaseBoundary != nil {
			defer releaseBoundary()
		}
	} else {
		err = guardErr
	}
	unlock()
	if err != nil {
		return result, true, err
	}
	// The actual publication may have queued behind another writer. A second
	// owner observation checks the same cuts across commit, including any
	// original retirement that joined while the writer was queued.
	timing.setPhase("committed_input_revalidation")
	if err = n.revalidateRecordingHostInputs(holdCtx, info, recording, prefix, leases, retiredInputs, readContinuations, drainingInputs, false); err != nil {
		return result, true, err
	}
	// The last input revalidation consumed the derived history. The release
	// phase uses the committed receipt, input leases and the native readback.
	history.close()
	commitHash, err := recordingHostReceiptHash(result)
	if err != nil {
		return result, true, err
	}
	timing.setPhase("native_release")
	heldDrainingStops := map[string]bool{}
	if phase == "stop" {
		for id, input := range drainingInputs {
			domain := prefix.Domains[input.domainIndex]
			if !recordingDrainingStopCut(domain) {
				continue
			}
			root := input.physicalOwner()
			root.mu.Lock()
			wire := root.recordingWireObservationLocked().wire
			root.mu.Unlock()
			heldDrainingStops[id] = wire.ReadBytes == domain.Cut.HostWire.Bytes &&
				wire.ReadSHA256 == domain.Cut.HostWire.SHA256 && wire.ReadError == "" && len(input.wireReadErrors) == 0
		}
	}
	_, releaseDisposition, releaseErr := n.releaseHostCaptureCheckpoint(ctx, s, checkpointID, iossimcapture.CheckpointExpected{
		CutEpoch: cut.CutEpoch, RosterSHA256: cut.RosterSHA256, ProducerReceiptSHA256: cut.ProducerReceiptSHA256}, commitHash)
	releaseDispatched = releaseDisposition == hostCaptureCheckpointDispatchedOrUnknown
	err = releaseErr
	// Resume TLS input before any later operation can await responses. Native
	// release failures keep their original control owner; never send it again.
	for _, input := range leases {
		input.releaseCut()
	}
	if err != nil {
		return result, true, err
	}
	releaseCtx, cancelRelease := capturePersistence(ctx)
	defer cancelRelease()
	timing.setPhase("released_receipt")
	released, err := n.readHostCaptureCheckpointReceipt(releaseCtx, s, checkpointID, &cut)
	if err != nil || released.ReleaseState != "released" || released.HostCommitReceiptSHA256 != commitHash {
		return result, true, errors.Join(err, errors.New("NETWORK_RECORDING_CHECKPOINT_RELEASE_UNCONFIRMED"))
	}
	// Reading the release can fill the journal cache again. The typed receipt
	// already owns the verified references needed for publication.
	pages.releasePages()
	drainingStopReads := map[string]hostCaptureTCPEventRef{}
	if len(drainingInputs) != 0 {
		timing.setPhase("released_input_retirement")
		for _, id := range slices.Sorted(maps.Keys(drainingInputs)) {
			input := drainingInputs[id]
			domain := prefix.Domains[input.domainIndex]
			if heldDrainingStops[id] {
				read, readErr := n.releasedRecordingDrainingStopRead(releaseCtx, cut, released, domain)
				if readErr != nil {
					return result, true, readErr
				}
				if read.EventID != "" {
					drainingStopReads[id] = read
					delete(readContinuations, id)
					continue
				}
			}
			record, joinErr := n.joinRecordingHostInputRetirement(releaseCtx, info, recording, cut, domain, input)
			if joinErr != nil {
				return result, true, errors.Join(errors.New("NETWORK_RECORDING_RELEASE_INPUT_RETIREMENT_UNCONFIRMED"), joinErr)
			}
			retiredInputs[id] = record
			delete(readContinuations, id)
		}
	}
	timing.setPhase("release_publication")
	result, handled, err = n.publishRecordingHostRelease(releaseCtx, workspace, bindingID, item.EvidenceID, phase, result, commitHash, released, retiredInputs, readContinuations, drainingStopReads)
	if err == nil {
		timing.setPhase("complete")
	}
	return result, handled, err
}

// Measure and allocate one complete immutable prefix. Geometric buffer growth
// briefly charges both allocations, even when the final encoded proof fits.
// Marshal one domain at a time in both passes so encoder scratch stays bounded.
func (n *Netplane) publishRecordingHostPrefix(ctx context.Context, workspace string, prefix recordingHostPrefix) (contracts.EvidenceItem, func(), error) {
	var item contracts.EvidenceItem
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	reserve := func(size int) bool {
		if pages != nil && pages.charge != 0 {
			if acquireRecordingMemory(n.captureMemory, workspace, size, pages) {
				return true
			}
			// A cache miss must not reduce the existing output budget once
			// the reusable pages have been released.
			pages.releasePages()
		}
		return n.captureMemory.acquire(workspace, size)
	}
	budget := func(stage string, required int) error {
		slog.Info("Host recording prefix allocation refused", "checkpointId", prefix.Producer.CheckpointID,
			"stage", stage, "requiredBytes", required, "availableBytes", n.captureMemory.available(workspace))
		return errors.New("NETWORK_RECORDING_PREFIX_MEMORY_BUDGET")
	}
	marshal := func(value any, emit func([]byte) error, header bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		bound, err := evidence.MetadataSizeBound(value)
		if err != nil {
			return err
		}
		// Marshal retains encoder scratch and returns an independent copy.
		scratch := int(bound) * 3
		if !reserve(scratch) {
			return budget("marshal_scratch", scratch)
		}
		defer n.captureMemory.release(workspace, scratch)
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if int64(len(encoded)) > bound {
			return budget("marshal_bound", len(encoded))
		}
		if header {
			encoded = encoded[:len(encoded)-1]
		}
		return emit(encoded)
	}
	write := func(emit func([]byte) error) error {
		if err := marshal(prefix.recordingHostPrefixHeader, emit, true); err != nil {
			return err
		}
		if err := emit([]byte(`,"domains":[`)); err != nil {
			return err
		}
		for i := range prefix.Domains {
			if i != 0 {
				if err := emit([]byte{','}); err != nil {
					return err
				}
			}
			if err := marshal(&prefix.Domains[i], emit, false); err != nil {
				return err
			}
		}
		return emit([]byte{']', '}'})
	}
	size := 0
	if err := write(func(part []byte) error {
		if len(part) > n.captureMemory.workspaceLimit-size {
			return budget("encoded_limit", size+len(part))
		}
		size += len(part)
		return nil
	}); err != nil {
		return item, nil, err
	}
	if !reserve(size) {
		return item, nil, budget("encoded_prefix", size)
	}
	defer n.captureMemory.release(workspace, size)
	raw := make([]byte, 0, size)
	if err := write(func(part []byte) error {
		if len(part) > size-len(raw) {
			return errors.New("NETWORK_RECORDING_PREFIX_SIZE_CHANGED")
		}
		raw = append(raw, part...)
		return nil
	}); err != nil {
		return item, nil, err
	}
	if len(raw) != size {
		return item, nil, errors.New("NETWORK_RECORDING_PREFIX_SIZE_CHANGED")
	}
	return n.Evidence.PutPinned(ctx, workspace, "network_recording_input_prefix", raw)
}

func (n *Netplane) publishRecordingHostRelease(ctx context.Context, workspace, bindingID, prefixID, phase string, boundary store.NetworkRecordingBoundaryReceipt, hash string, released hostCaptureCheckpointReceipt, retiredInputs map[string]store.NetworkTransportEvidenceRecord, readContinuations map[string]recordingHTTP1ReadContinuation, drainingStopReads map[string]hostCaptureTCPEventRef) (store.NetworkRecordingBoundaryReceipt, bool, error) {
	var retired []store.NetworkTransportEvidenceRecord
	for _, id := range slices.Sorted(maps.Keys(retiredInputs)) {
		retired = append(retired, retiredInputs[id])
	}
	proof := recordingHostBoundaryRelease{RetiredInputs: retired, DrainingStopReads: drainingStopReads, Contract: recordingHostPrefixContract, Phase: phase, PrefixEvidenceID: prefixID, Boundary: boundary, BoundarySHA256: hash, Released: released}
	for _, id := range slices.Sorted(maps.Keys(readContinuations)) {
		proof.HTTP1Reads = append(proof.HTTP1Reads, readContinuations[id])
	}
	bound, err := evidence.MetadataSizeBound(proof)
	if err != nil {
		return boundary, true, err
	}
	if !n.captureMemory.acquire(workspace, int(bound)) {
		return boundary, true, errors.New("NETWORK_RECORDING_PREFIX_MEMORY_BUDGET")
	}
	defer n.captureMemory.release(workspace, int(bound))
	raw, err := json.Marshal(proof)
	if err != nil {
		return boundary, true, err
	}
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return boundary, true, err
	}
	defer binding.admission.Unlock()
	var current store.NetworkRecordingDocument
	revision, err := n.DB.GetInWorkspace(ctx, "network_recording", boundary.Recording.RecordingID, workspace, &current)
	if err != nil || !reflect.DeepEqual(current, boundary.Recording) {
		return boundary, true, errors.Join(err, errors.New("NETWORK_RECORDING_RELEASE_BOUNDARY_CHANGED"))
	}
	for _, record := range retired {
		id := record.EvidenceRefs[0] // the verified original TCP host event has exactly one receipt
		guards = append(guards, store.Doc{Kind: "evidence", ID: id, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var item contracts.EvidenceItem
			if contracts.DecodeJSON(raw, &item) != nil || item.EvidenceID != id || item.WorkspaceID != workspace || item.Kind != "network_tcp_host_retirement" || item.Availability != "available" || item.Hash != record.MetadataHash {
				return recordingPrefixError("host input retirement evidence changed before release publication")
			}
			return nil
		}})
	}
	items, release, err := n.Evidence.PutStagePinned(ctx, workspace, []evidence.StageWrite{{Kind: "network_recording_boundary_release", Body: raw}},
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			current.EvidenceRefs = append(current.EvidenceRefs, items[0].EvidenceID)
			current.EvidenceRefs = append(current.EvidenceRefs, released.EvidenceRefs...)
			for _, read := range drainingStopReads {
				current.EvidenceRefs = append(current.EvidenceRefs, read.EvidenceID)
			}
			for _, record := range retired {
				current.EvidenceRefs = append(current.EvidenceRefs, record.EvidenceRefs...)
			}
			sort.Strings(current.EvidenceRefs)
			current.EvidenceRefs = slices.Compact(current.EvidenceRefs)
			return append(guards, store.Doc{Kind: "network_recording", ID: current.RecordingID, Workspace: workspace, Expected: &revision, Value: current}),
				[]store.EventData{{Workspace: workspace, Kind: "network.recording_checkpoint_released", Subject: current.RecordingID, Data: map[string]any{"checkpointId": boundary.CheckpointID, "phase": phase, "releaseEvidenceId": items[0].EvidenceID}}}, nil
		})
	if err == nil {
		release()
		boundary.Recording = current
	}
	_ = items
	return boundary, true, err
}

type recordingHostSourceBoundary struct {
	CheckpointID     string
	ReleaseThrough   uint64
	KnowledgeThrough int64
	ProofThrough     int64
}

// recordingHostSourceBoundary returns the finite provider journal boundary and
// original connection roster sealed by the stop checkpoint. The release record
// already proves the exact checkpoint and owner; no current provider watermark
// is inferred.
func (n *Netplane) recordingHostSourceBoundary(ctx context.Context, workspace string, recording store.NetworkRecordingDocument) (recordingHostSourceBoundary, bool, error) {
	if recording.WorkspaceID != workspace || recording.BindingID == "" || recording.RecordingID == "" || recording.ThroughSeq == nil {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_BOUNDARY_OWNER_CHANGED")
	}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", recording.BindingID, workspace, &binding); err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	if !isHostCapture(session) {
		return recordingHostSourceBoundary{}, false, nil
	}
	// Release proof publication happens after the native gate resumes, so it
	// cannot also serve as the recording's knowledge cutoff. The stop boundary
	// transaction recorded the immutable database frontier before publishing
	// network.recording_stopping. Facts committed after that frontier, including
	// the later release proof and unrelated resumed traffic, are not knowledge
	// for this recording.
	seq, err := n.DB.Seq(ctx)
	if err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	proofThrough, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	events, err := n.DB.NetworkRecordingBoundaryEvents(ctx, workspace, recording.RecordingID, proofThrough)
	if err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	var stopBoundary, stopRelease store.NetworkRecordingBoundaryEvent
	boundaryFound, releaseFound := false, false
	for _, event := range events {
		if event.Phase != "stop" {
			continue
		}
		if event.ReleaseEvidenceID == "" {
			if boundaryFound {
				return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_RELEASE_AMBIGUOUS")
			}
			stopBoundary, boundaryFound = event, true
			continue
		}
		if releaseFound {
			return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_RELEASE_AMBIGUOUS")
		}
		stopRelease, releaseFound = event, true
	}
	if !boundaryFound || !releaseFound || stopBoundary.CheckpointID == "" || stopBoundary.CheckpointID != stopRelease.CheckpointID ||
		stopBoundary.BoundarySeq != *recording.ThroughSeq || stopRelease.Sequence <= stopBoundary.Sequence {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_RELEASE_MISSING")
	}
	raw, item, release, err := n.Evidence.ReadOwned(ctx, stopRelease.ReleaseEvidenceID, workspace)
	if err != nil {
		return recordingHostSourceBoundary{}, false, err
	}
	defer release()
	var proof recordingHostBoundaryRelease
	if item.Kind != "network_recording_boundary_release" || item.Hash != digest.Hash(raw) || contracts.DecodeJSON(raw, &proof) != nil {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_RELEASE_CHANGED")
	}
	if proof.Contract != recordingHostPrefixContract || proof.Phase != "stop" || proof.Boundary.CheckpointID != stopBoundary.CheckpointID ||
		proof.Boundary.Recording.RecordingID != recording.RecordingID || proof.Boundary.Recording.WorkspaceID != workspace ||
		proof.Boundary.Recording.BindingID != recording.BindingID || proof.Boundary.Recording.AttemptID != recording.AttemptID ||
		proof.Released.ReleaseState != "released" || proof.Released.HostCommitReceiptSHA256 != proof.BoundarySHA256 ||
		proof.Released.Released.EventID == "" || proof.Released.Released.Sequence <= proof.Released.Sealed.Sequence {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_RELEASE_UNCONFIRMED")
	}
	boundary := recordingHostSourceBoundary{CheckpointID: stopBoundary.CheckpointID, ReleaseThrough: proof.Released.Released.Sequence, KnowledgeThrough: stopBoundary.BoundarySeq, ProofThrough: stopRelease.Sequence}
	if boundary.KnowledgeThrough <= 0 || boundary.ProofThrough < boundary.KnowledgeThrough {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_KNOWLEDGE_INVALID")
	}
	checkpoint := proof.Released.CurrentStatus.Checkpoint
	if checkpoint == nil || checkpoint.SourceCount != uint64(len(proof.Released.Sources)) ||
		checkpoint.RosterSHA256 != proof.Released.RosterSHA256 || proof.Released.CheckpointID != boundary.CheckpointID ||
		proof.Released.Sealed.EventID == "" || proof.Released.Sealed.Sequence == 0 || proof.Released.Sealed.Sequence > boundary.ReleaseThrough ||
		proof.Released.Released.Sequence != boundary.ReleaseThrough {
		return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_ROSTER_CHANGED")
	}
	if len(proof.Released.Sources) == 0 {
		// An empty roster freezes no existing source at the cut. Sources first
		// admitted after the cut remain independently represented by
		// SourceReleases and must not make the empty roster impossible.
		if checkpoint.SourceCount != 0 || proof.Released.RosterSHA256 != digest.Hash([]byte("[]")) {
			return recordingHostSourceBoundary{}, false, errors.New("NETWORK_RECORDING_SOURCE_ROSTER_CHANGED")
		}
	}
	return boundary, true, nil
}

func (n *Netplane) prepareRecordingRetiredHost(ctx context.Context, workspace string, binding contracts.Binding, producer hostCaptureCheckpointReceipt, domain *recordingHostInputDomain, through int64) error {
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, domain.Native.ConnectionID, through)
	if err != nil || record == nil {
		return err
	}
	host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
	if err != nil || host.RetiredInput == nil {
		return err
	}
	capture, owned, err := n.hostCaptureSourceForTransport(ctx, workspace, binding, nil, host.TunnelID, domain.Native.ConnectionID)
	if err != nil {
		return err
	}
	if !owned || capture != producer.CaptureID {
		return errors.New("NETWORK_RECORDING_RETIRED_SOURCE_ASSOCIATION_CHANGED")
	}
	return attachRecordingRetiredHost(workspace, binding, producer, domain, *record, host)
}

func retiredHostNativePrefix(native hostRecordingNativeSource, producer hostCaptureCheckpointReceipt) (inputCheckpointPrefix, inputCheckpointPrefix, bool) {
	if native.ReservationTerminal != nil || native.PreCarrier != nil {
		return inputCheckpointPrefix{}, inputCheckpointPrefix{}, false
	}
	if c := native.Current; c != nil {
		if c.ConnectionID != native.ConnectionID || c.ReservationID != native.ReservationID || c.SourceEpoch != native.SourceEpoch || c.AdmissionOrdinal != native.AdmissionOrdinal || c.HostAssociation != "connected" || c.InputPrefixState != "carrier" || c.ObservedOffset > math.MaxInt64 || c.SendCompletedOffset > math.MaxInt64 {
			return inputCheckpointPrefix{}, inputCheckpointPrefix{}, false
		}
		return inputCheckpointPrefix{Bytes: int64(c.ObservedOffset), SHA256: c.ObservedSHA256}, inputCheckpointPrefix{Bytes: int64(c.SendCompletedOffset), SHA256: c.SendCompletedSHA256}, true
	}
	if t := native.Terminal; t != nil && t.CallbacksJoined && native.Closed.EventID != "" && native.Closed.Sequence <= producer.HistoryThrough {
		return inputCheckpointPrefix{Bytes: t.ClientReadBytes, SHA256: t.ClientObservedSHA256}, inputCheckpointPrefix{Bytes: t.ClientSendCompletedBytes, SHA256: t.ClientSendCompletedSHA256}, true
	}
	return inputCheckpointPrefix{}, inputCheckpointPrefix{}, false
}

func attachRecordingRetiredHost(workspace string, binding contracts.Binding, producer hostCaptureCheckpointReceipt, domain *recordingHostInputDomain, record store.NetworkTransportEvidenceRecord, host *tcpHostReceipt) error {
	observed, sent, valid := retiredHostNativePrefix(domain.Native, producer)
	if !valid || host == nil || host.Connect != nil || host.RetiredInput == nil || !host.RetiredInputWireErrorsOwned || !host.MatchesBinding(workspace, binding) || host.NativeConnectionID != domain.Native.ConnectionID || host.TunnelID == "" || observed != sent || host.RetiredInput.Wire != observed || (inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}) != observed || !verifyRetiredProtocolInput(host.RetiredInput, host.TunnelID) {
		return errors.New("NETWORK_RECORDING_RETIRED_INPUT_UNCONFIRMED")
	}
	cut := inputCheckpointCut{CheckpointID: producer.CheckpointID, SourceID: host.TunnelID, Observed: observed, Sent: sent, HostWire: observed}
	domain.Cut = cut
	domain.RetiredHost = &recordingRetiredHostDomain{Contract: "network_recording_retired_host_v1", Cut: cut, HostReceipt: record, Host: host}
	domain.Publications = append([]store.NetworkRequestPublication{}, host.RetiredInput.Publications...)
	domain.EvidenceRefs = append(domain.EvidenceRefs, record.EvidenceRefs...)
	return nil
}

func recordingRetiredInput(domain recordingHostInputDomain) *retiredProtocolInputFacts {
	if p := domain.RetiredHost; p != nil && p.Host != nil {
		return p.Host.RetiredInput
	}
	return nil
}

// This error contains only owner identities, counters and boolean states.
// The source event preserves the exact rejection without retaining traffic.
type connectCheckpointError struct{ Code, Reason, Details string }

func (e *connectCheckpointError) Error() string {
	return e.Code + ": reason=" + e.Reason + " " + e.Details
}

type connectReadErrorSlot struct {
	Owner string `json:"owner"`
	Index int    `json:"index"`
}
type connectReadErrorPartition struct {
	childErrors    []error
	Contract       string                      `json:"contract"`
	ParentDomainID string                      `json:"parentDomainId"`
	ChildDomainID  string                      `json:"childDomainId"`
	PhysicalErrors int                         `json:"physicalErrors"`
	ParentCount    int                         `json:"parentCount"`
	ChildCount     int                         `json:"childCount"`
	Slots          []connectReadErrorSlot      `json:"slots"`
	Parent         []retiredReadInterrupt      `json:"parent"`
	Child          []retiredReadInterrupt      `json:"child"`
	ChildTLS       *tlsHTTP1InterruptInventory `json:"childTls,omitempty"`
}

func (p *connectReadErrorPartition) UnmarshalJSON(raw []byte) error {
	if !requiredJSONFields(raw, "contract", "parentDomainId", "childDomainId", "physicalErrors", "parentCount", "childCount", "slots", "parent", "child") {
		return errors.New("NETWORK_RECORDING_CONNECT_READ_PARTITION_FIELDS_MISSING")
	}
	type current connectReadErrorPartition
	var decoded current
	if err := contracts.DecodeJSON(raw, &decoded); err != nil {
		return err
	}
	*p = connectReadErrorPartition(decoded)
	return nil
}

type connectReadOwnerSnapshot struct {
	joined                                  error
	plain                                   []retiredReadInterrupt
	tls                                     *tlsHTTP1InterruptInventory
	expected                                int64
	pending, ending, readError, deadlineSet bool
}

func snapshotConnectReadOwner(c *retiringTunnelHTTPConn, parent bool) connectReadOwnerSnapshot {
	if c == nil {
		return connectReadOwnerSnapshot{plain: []retiredReadInterrupt{}}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := connectReadOwnerSnapshot{joined: c.result.http1ReadInterruptErr, expected: c.result.http1ReadInterruptCount, plain: append([]retiredReadInterrupt{}, c.result.readInterrupts...), pending: c.http1ReadAbort || c.httpHijacking || c.http1ReadAbortErr != nil || c.httpHijackReadErr != nil, ending: c.closing || c.localCloseStarted || c.ctx.Err() != nil, readError: c.result.applicationReadErr != nil, deadlineSet: !c.readDeadline.IsZero()}
	if parent && c.result.httpHijackReadErr != nil {
		s.joined = errors.Join(s.joined, c.result.httpHijackReadErr)
		s.expected++
	}
	if owner := tlsCheckpointOwner(c.Conn); owner != nil {
		s.tls = owner.http1InterruptInventory()
	}
	return s
}

// Every original physical error has exactly one qualified protocol owner.
// The ordered slots bind local read tickets to the physical error order; equal
// text or equal local ticket numbers across domains never establish ownership.
func (o *connectLiveInputOwner) checkpointReadOwners(raw []error) (liveInputCheckpointFacts, *connectReadErrorPartition, error) {
	var zero liveInputCheckpointFacts
	actualOwner, ownerErr := recordingConnectOwners(o.parent, o.child)
	_, childHTTP, childClosed := o.child.liveInputOwners()
	parent := snapshotConnectReadOwner(o.http, true)
	child := snapshotConnectReadOwner(childHTTP, false)
	partition := &connectReadErrorPartition{Contract: "go_connect_original_read_partition_v1", ParentDomainID: o.parent.id, ChildDomainID: o.child.id, PhysicalErrors: len(raw), Parent: parent.plain, Child: child.plain, ChildTLS: child.tls, Slots: []connectReadErrorSlot{}}
	var parentErrors, childErrors []error
	masks := make([]uint8, len(raw))
	for i, e := range raw {
		if errors.Is(parent.joined, e) {
			masks[i] |= 1
		}
		if errors.Is(child.joined, e) {
			masks[i] |= 2
		}
		switch masks[i] {
		case 1:
			partition.Slots = append(partition.Slots, connectReadErrorSlot{Owner: "parent", Index: len(parentErrors)})
			parentErrors = append(parentErrors, e)
		case 2:
			partition.Slots = append(partition.Slots, connectReadErrorSlot{Owner: "child", Index: len(childErrors)})
			childErrors = append(childErrors, e)
		}
	}
	partition.ParentCount, partition.ChildCount = len(parentErrors), len(childErrors)
	reject := func(reason string) (liveInputCheckpointFacts, *connectReadErrorPartition, error) {
		return zero, nil, &connectCheckpointError{Code: "NETWORK_RECORDING_CONNECT_READ_SCOPE_UNRESOLVED", Reason: reason, Details: fmt.Sprintf("parent=%s child=%s physicalErrors=%d parentErrors=%d childErrors=%d parentExpected=%d childExpected=%d masks=%v parentPending=%t childPending=%t parentEnding=%t childEnding=%t childClosed=%t parentReadError=%t childReadError=%t parentDeadlineSet=%t childDeadlineSet=%t parentProvenance=%d childProvenance=%d childTls=%t", o.parent.id, o.child.id, len(raw), len(parentErrors), len(childErrors), parent.expected, child.expected, masks, parent.pending, child.pending, parent.ending, child.ending, childClosed, parent.readError, child.readError, parent.deadlineSet, child.deadlineSet, len(parent.plain), len(child.plain), child.tls != nil)}
	}
	if ownerErr != nil || actualOwner != o {
		return reject("connect_owner_changed")
	}
	for _, mask := range masks {
		if mask == 0 {
			return reject("physical_error_unowned")
		}
		if mask == 3 {
			return reject("physical_error_multiple_owners")
		}
	}
	if parent.pending || child.pending {
		return reject("original_qualification_pending")
	}
	if parent.ending || child.ending || childClosed {
		return reject("original_owner_ending")
	}
	if parent.readError || child.readError || parent.deadlineSet {
		return reject("original_read_or_deadline_error")
	}
	if int64(len(parentErrors)) != parent.expected || int64(len(childErrors)) != child.expected {
		return reject("qualified_count_changed")
	}
	if len(parent.plain) != len(parentErrors) || parent.tls != nil {
		return reject("parent_original_provenance")
	}
	if child.tls != nil {
		if len(child.plain) != 0 || int(child.tls.WireErrors) != len(childErrors) {
			return reject("child_tls_provenance")
		}
	} else if len(child.plain) != len(childErrors) {
		return reject("child_plain_provenance")
	}
	if len(childErrors) > 0 {
		if childHTTP == nil {
			return reject("child_reader_unavailable")
		}
		if err := childHTTP.checkpointHTTP1WireReadErrors(childErrors); err != nil {
			return reject("child_original_interrupt_unconfirmed")
		}
	}
	header, err := o.headerCheckpoint(parentErrors)
	if err != nil {
		var failure *connectCheckpointError
		if errors.As(err, &failure) {
			_, _, scopeErr := reject(failure.Reason)
			var scopeFailure *connectCheckpointError
			if errors.As(scopeErr, &scopeFailure) {
				failure.Details += " " + scopeFailure.Details
			}
		}
		return zero, nil, err
	}
	// Readers may advance while the two owner locks were observed. A fresh
	// snapshot must preserve this exact ownership and provenance transaction.
	nowParent := snapshotConnectReadOwner(o.http, true)
	nowChild := snapshotConnectReadOwner(childHTTP, false)
	_, currentChild, closed := o.child.liveInputOwners()
	if closed || currentChild != childHTTP || !reflect.DeepEqual(parent, nowParent) || !reflect.DeepEqual(child, nowChild) {
		return reject("partition_owner_frontier_changed")
	}
	partition.childErrors = append([]error{}, childErrors...)
	return header, partition, nil
}
