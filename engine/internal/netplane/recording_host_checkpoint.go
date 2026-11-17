package netplane

import (
	"context"
	"encoding/json"
	"errors"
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

const recordingHostPrefixContract = "network_host_recording_input_prefix_v3"

// Bounds the complete source inventory, including terminal history. Native
// hold capacity and evidence-write count are different resource dimensions.
const recordingCheckpointSourceLimit = 1024

// One physical source, with the transferred header and child prefix in their
// original domains. No child offset is presented as another native TCP cut.
type recordingConnectInputPrefix struct {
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
	Live             liveInputCheckpointFacts        `json:"live"`
}

type recordingHostInputDomain struct {
	FailedDial                   *recordingFailedDialDomain        `json:"failedDial,omitempty"`
	HeldFailedDial               *recordingHeldFailedDialDomain    `json:"heldFailedDial,omitempty"`
	RetiredHost                  *recordingRetiredHostDomain       `json:"retiredHost,omitempty"`
	Connect                      *recordingConnectInputPrefix      `json:"connect,omitempty"`
	Native                       hostRecordingNativeSource         `json:"native"`
	Cut                          inputCheckpointCut                `json:"cut"`
	Live                         *liveInputCheckpointFacts         `json:"live,omitempty"`
	Terminal                     *tcpHostReceipt                   `json:"terminal,omitempty"`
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

type recordingHostPrefix struct {
	Contract    string                       `json:"contract"`
	Phase       string                       `json:"phase"`
	RecordingID string                       `json:"recordingId"`
	BindingID   string                       `json:"bindingId"`
	Producer    hostCaptureCheckpointReceipt `json:"producer"`
	Domains     []recordingHostInputDomain   `json:"domains"`
}

type recordingHostInputLease struct {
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

// The caller owns all returned leases, including on an error. Waiting here
// holds no binding admission, capture-entry lock or database transaction.
func (n *Netplane) prepareRecordingHostPrefix(ctx context.Context, s Session, binding contracts.Binding, cut hostCaptureCheckpointReceipt) (prefix recordingHostPrefix, leases []recordingHostInputLease, err error) {
	prefix = recordingHostPrefix{Contract: recordingHostPrefixContract, BindingID: binding.BindingID, Producer: cut, Domains: []recordingHostInputDomain{}}
	native, err := n.hostRecordingSourceInventory(ctx, s, cut)
	if err != nil {
		return prefix, leases, err
	}
	if len(native) > recordingCheckpointSourceLimit {
		return prefix, leases, errors.New("NETWORK_RECORDING_SOURCE_INVENTORY_CAPACITY")
	}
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
	for id, child := range children {
		root := owners[id]
		if _, err := recordingConnectOwners(root, child); err != nil {
			return prefix, leases, err
		}
	}
	for _, source := range native {
		domain := recordingHostInputDomain{Native: source, Publications: []store.NetworkRequestPublication{}, EvidenceRefs: append([]string{}, source.EvidenceRefs...)}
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
			owner := owners[source.ConnectionID]
			closed := false
			if owner != nil {
				_, _, closed = owner.liveInputOwners()
			}
			if owner == nil || closed {
				sequence, readErr := n.DB.Seq(ctx)
				if readErr != nil {
					return prefix, leases, readErr
				}
				through, parseErr := strconv.ParseInt(sequence, 10, 64)
				if parseErr != nil {
					return prefix, leases, parseErr
				}
				var refs []string
				domain.HeldFailedDial, refs, err = n.recordingHeldFailedDial(ctx, s.WorkspaceID, binding, source, inputCheckpointCut{CheckpointID: cut.CheckpointID}, through)
				if err != nil {
					return prefix, leases, err
				}
				if domain.HeldFailedDial == nil {
					if err = n.prepareRecordingRetiredHost(ctx, s, binding, cut, &domain, through); err != nil {
						return prefix, leases, err
					}
					if domain.RetiredHost == nil {
						return prefix, leases, errors.New("NETWORK_RECORDING_LIVE_INPUT_OWNER_MISSING")
					}
				} else {
					domain.Cut = domain.HeldFailedDial.Cut
					domain.EvidenceRefs = append(domain.EvidenceRefs, refs...)
				}
			} else {
				if owner.wire == nil || source.Current.ObservedOffset > math.MaxInt64 {
					return prefix, leases, errors.New("NETWORK_RECORDING_LIVE_INPUT_OWNER_MISSING")
				}
				observed := inputCheckpointPrefix{Bytes: int64(source.Current.ObservedOffset), SHA256: source.Current.ObservedSHA256}
				sent := inputCheckpointPrefix{Bytes: int64(source.Current.SendCompletedOffset), SHA256: source.Current.SendCompletedSHA256}
				wire, waitErr := owner.wire.AwaitReadPrefix(ctx, sent.Bytes, sent.SHA256)
				if waitErr != nil {
					var ended *vpntunnel.TCPInputCheckpointSourceEndedError
					if owner.parentTunnelID != "" || !errors.As(waitErr, &ended) || ended.LocalClosed || wire.ReadBytes != sent.Bytes || wire.ReadSHA256 != sent.SHA256 {
						return prefix, leases, waitErr
					}
				}
				wireReadErrors, wireErr := recordingHostWireReadErrors(owner, wire)
				if wireErr != nil {
					return prefix, leases, errors.Join(waitErr, wireErr)
				}
				domain.WireReadError = wire.ReadError
				domain.HTTP1ReadInterruptWireErrors = int64(len(wireReadErrors))
				domain.Cut = inputCheckpointCut{CheckpointID: cut.CheckpointID, SourceID: owner.id, Observed: observed, Sent: sent,
					HostWire: inputCheckpointPrefix{Bytes: wire.ReadBytes, SHA256: wire.ReadSHA256}}
				if child := children[source.ConnectionID]; child != nil {
					input, checkpointErr := prepareRecordingConnectPrefix(ctx, owner, child, &domain, wireReadErrors)
					leases = append(leases, input)
					if checkpointErr != nil {
						return prefix, leases, checkpointErr
					}
				} else {
					facts, lease, checkpointErr := owner.recordingInputCheckpoint(ctx, domain.Cut)
					leases = append(leases, recordingHostInputLease{owner: owner, cut: domain.Cut, lease: lease, facts: facts, wireReadErrors: wireReadErrors})
					if checkpointErr != nil {
						return prefix, leases, checkpointErr
					}
					domain.Live = &facts
					domain.Publications, err = awaitInputCheckpointPublications(ctx, facts)
				}
			}
		} else {
			err = n.prepareRecordingTerminalDomain(ctx, s, binding, &domain, cut)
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
	}
	return prefix, leases, nil
}

// A source absent from the held roster is not empty. Join its actual native
// terminal to the original host receipt, parser prefix and first publications.
func (n *Netplane) prepareRecordingTerminalDomain(ctx context.Context, s Session, binding contracts.Binding, domain *recordingHostInputDomain, producer hostCaptureCheckpointReceipt) error {
	historyThrough := producer.HistoryThrough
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
	host, err := n.verifyTCPHostReceipt(ctx, s.WorkspaceID, *record)
	if err != nil {
		return err
	}
	if host.Connect != nil || host.BindingID != binding.BindingID {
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
	// Only the original pre-cut closed producer may supply this finite domain.
	// Current/roster sources cannot acquire terminal status from a later dial.
	if host.FailedDial != nil && domain.Native.Current == nil {
		var refs []string
		domain.FailedDial, refs, err = n.recordingFailedDial(ctx, s.WorkspaceID, binding, host, domain.Native.Terminal, through, historyThrough)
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
		if domain.TLSPreapplication == nil {
			return errors.New("NETWORK_RECORDING_TERMINAL_WIRE_UNCONFIRMED")
		}
	}
	domain.Terminal = host
	domain.Cut = inputCheckpointCut{SourceID: host.TunnelID,
		Observed: inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientReadBytes, SHA256: domain.Native.Terminal.ClientObservedSHA256},
		Sent:     inputCheckpointPrefix{Bytes: domain.Native.Terminal.ClientSendCompletedBytes, SHA256: domain.Native.Terminal.ClientSendCompletedSHA256},
		HostWire: inputCheckpointPrefix{Bytes: host.Wire.ReadBytes, SHA256: host.Wire.ReadSHA256}}
	domain.EvidenceRefs = append(domain.EvidenceRefs, record.EvidenceRefs...)
	if domain.FailedDial != nil {
		return nil
	}
	if domain.TLSPreapplication != nil {
		domain.EvidenceRefs = append(domain.EvidenceRefs, domain.TLSPreapplication.TLSPreapplicationEvidenceRef)
		return nil
	}
	prefix, empty := recordingTerminalRequestPrefix(host)
	if prefix == nil && !empty {
		return errors.New("NETWORK_RECORDING_TERMINAL_REQUEST_DOMAIN_UNCONFIRMED")
	}
	if empty {
		return nil
	}
	var cursor int64
	byOrdinal := map[uint64]store.NetworkRequestPublication{}
	for {
		changes, next, more, err := n.DB.NetworkFlowChanges(ctx, s.WorkspaceID, binding.BindingID, cursor, 100)
		if err != nil {
			return err
		}
		for _, change := range changes {
			var flow contracts.Flow
			if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
				return err
			}
			if flow.TransportFacts == nil || flow.TransportFacts.TunnelID != host.TunnelID || flow.TransportFacts.NativeConnectionID != domain.Native.ConnectionID {
				continue
			}
			source, err := n.DB.GetNetworkFlowSource(ctx, s.WorkspaceID, flow.FlowID)
			if err != nil {
				return err
			}
			if source.Admission == nil || source.Admission.DomainID != host.TunnelID || source.Admission.FlowID != flow.FlowID || source.Admission.Ordinal == 0 || change.StartedSequence <= 0 {
				return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_MISSING")
			}
			publication := store.NetworkRequestPublication{Admission: *source.Admission, Source: source, FirstPublicationSeq: change.StartedSequence}
			if previous, exists := byOrdinal[source.Admission.Ordinal]; exists && !reflect.DeepEqual(previous, publication) {
				return errors.New("NETWORK_RECORDING_TERMINAL_ADMISSION_CHANGED")
			}
			byOrdinal[source.Admission.Ordinal] = publication
		}
		cursor = next
		if !more {
			break
		}
	}
	if int64(len(byOrdinal)) != prefix.AdmittedRequests {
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
	empty := host.emptyTLSApplicationForHostTerminal() ||
		host.emptyTLSFieldsPresent && host.Protocol == "tls" && host.TLSHandshakeComplete && host.TLSRecordBoundaries &&
			!host.Cancelled && host.Terminal == "" && host.CloseError == "" && host.DecodedRequests == 0 &&
			host.Wire.ReadEOF && host.Wire.ReadError == "" && host.emptyTLSApplicationDomain()
	return nil, empty
}

// Join this physical source's original wire error objects with the same live
// plain HTTP/1 owner. String equality only binds the cumulative observer and
// error inventory; protocol ownership is proved by errors.Is, never by text.
func recordingHostWireReadErrors(owner *transparentIngress, wire *vpntunnel.TCPStreamFacts) ([]error, error) {
	owner.mu.Lock()
	readErrors := append([]error(nil), owner.wireReadErrors...)
	tlsOwner, httpOwner, closed := owner.liveTLS, owner.liveHTTP, owner.closed
	owner.mu.Unlock()
	var errorText string
	if err := errors.Join(readErrors...); err != nil {
		errorText = err.Error()
	}
	if errorText != wire.ReadError {
		return nil, errors.New("NETWORK_RECORDING_WIRE_ERROR_INVENTORY_CHANGED")
	}
	if len(readErrors) == 0 {
		return nil, nil
	}
	if owner.parentTunnelID != "" || httpOwner == nil || closed || owner.ctx.Err() != nil ||
		owner.protocol == "http" && tlsOwner != nil || owner.protocol == "tls" && tlsOwner == nil || owner.protocol != "http" && owner.protocol != "tls" {
		return nil, errors.New("NETWORK_RECORDING_WIRE_ERROR_OWNER_UNAVAILABLE")
	}
	httpOwner.mu.Lock()
	transferred := httpOwner.connectLive
	actualTLS := tlsCheckpointOwner(httpOwner.Conn)
	httpOwner.mu.Unlock()
	if actualTLS != tlsOwner || tlsOwner != nil && tlsOwner.sourceID != owner.id {
		return nil, errors.New("NETWORK_RECORDING_TLS_HTTP1_OWNER_CHANGED")
	}
	if transferred != nil {
		if transferred.parent != owner {
			return nil, errors.New("NETWORK_RECORDING_CONNECT_OWNER_CHANGED")
		}
		if _, err := transferred.headerCheckpoint(readErrors); err != nil {
			return nil, err
		}
	} else if err := httpOwner.checkpointHTTP1WireReadErrors(readErrors); err != nil {
		return nil, err
	}
	currentTLS, currentHTTP, currentClosed := owner.liveInputOwners()
	if currentTLS != tlsOwner || currentHTTP != httpOwner || currentClosed || owner.ctx.Err() != nil {
		return nil, errors.New("NETWORK_RECORDING_WIRE_ERROR_OWNER_CHANGED")
	}
	return readErrors, nil
}

func revalidateRecordingHostInputs(leases []recordingHostInputLease) error {
	for _, input := range leases {
		root := input.owner
		if input.root != nil {
			root = input.root
		}
		wire := root.wire.Snapshot()
		physicalCut := input.cut
		if input.connectFacts != nil {
			physicalCut.HostWire = input.connectFacts.Input.Combined
		}
		if wire.ReadBytes != physicalCut.HostWire.Bytes || wire.ReadSHA256 != physicalCut.HostWire.SHA256 {
			return errors.New("NETWORK_RECORDING_HOST_WIRE_FRONTIER_CHANGED")
		}
		readErrors, err := recordingHostWireReadErrors(root, wire)
		if err != nil {
			return err
		}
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
			header, err := owner.headerCheckpoint(readErrors)
			if err != nil {
				return err
			}
			ack, err := input.connectLease.snapshot()
			if err != nil {
				return err
			}
			saved := input.connectFacts
			if !reflect.DeepEqual(header.Admissions, saved.HeaderAdmissions) || ack.Input != saved.Input.Input || ack.Combined != saved.Input.Combined || ack.CheckpointID != saved.Input.CheckpointID || ack.ParentTunnelID != saved.ParentTunnelID || ack.TunnelID != saved.TunnelID {
				return errors.New("NETWORK_RECORDING_CONNECT_FRONTIER_CHANGED")
			}
		}
		facts, err := input.owner.revalidateRecordingInputCheckpoint(input.cut, input.lease)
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
	header, err := owner.headerCheckpoint(readErrors)
	if err != nil {
		return owned, err
	}
	owned.connectLease, err = owner.input.armCheckpoint(ctx, domain.Cut.CheckpointID, root.id, child.id, domain.Cut.HostWire)
	if err != nil {
		return owned, err
	}
	ack, err := owned.connectLease.snapshot()
	if err != nil {
		return owned, err
	}
	childCut := inputCheckpointCut{CheckpointID: domain.Cut.CheckpointID, SourceID: child.id, Observed: ack.Input, Sent: ack.Input, HostWire: ack.Input}
	owned.cut = childCut
	facts, lease, err := child.recordingInputCheckpoint(ctx, childCut)
	owned.lease, owned.facts = lease, facts
	if err != nil {
		return owned, err
	}
	// Re-read the continuation after the actual TLS/parser demand has joined.
	ack, err = owned.connectLease.snapshot()
	if err != nil {
		return owned, err
	}
	headerPubs, err := awaitInputCheckpointPublications(ctx, header)
	if err != nil {
		return owned, err
	}
	childPubs, err := awaitInputCheckpointPublications(ctx, facts)
	if err != nil {
		return owned, err
	}
	proof := &recordingConnectInputPrefix{Contract: "go_connect_composite_input_prefix_v1", PhysicalSource: owner.physical, ParentTunnelID: root.id, TunnelID: child.id, Authority: owner.authority, Status: owner.status, Handoff: owner.handoff, HeaderAdmissions: header.Admissions, Input: ack, Cut: childCut, Live: facts}
	owned.connectFacts = proof
	domain.Connect = proof
	domain.Publications = append(headerPubs, childPubs...)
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
	if _, err = n.DB.GetInWorkspace(ctx, "attempt", binding.AttemptID, s.WorkspaceID, &attempt); err != nil {
		return nil, err
	}
	var hold contracts.Hold
	if _, err = n.DB.Get(ctx, "hold", attempt.HoldID, &hold); err != nil {
		return nil, err
	}
	if device.Fenced || device.Epoch != attempt.EpochAtStart || device.SessionID != attempt.SessionIDAtStart || device.HoldID != hold.HoldID || hold.State != "active" || hold.WorkspaceID != s.WorkspaceID || hold.DeviceID != s.DeviceID || hold.OwnerKind != "run" || hold.OwnerID != attempt.RunID || hold.Epoch != device.Epoch || device.PreparationID == "" {
		return nil, errors.New("NETWORK_RECORDING_DEVICE_OWNER_CHANGED")
	}
	_, preparationGuards, err := n.captureNativeSource(ctx, s.WorkspaceID, device)
	if err != nil {
		return nil, err
	}
	guards := []store.Doc{
		{Kind: "host_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true},
		{Kind: "host_capture_lease", ID: r.ID, Workspace: s.WorkspaceID, Expected: &leaseRevision, ReadOnly: true},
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
		receipt, err := n.readHostCaptureCheckpointReceipt(ctx, s, checkpointID)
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
	Contract         string                                `json:"contract"`
	Phase            string                                `json:"phase"`
	PrefixEvidenceID string                                `json:"prefixEvidenceId"`
	Boundary         store.NetworkRecordingBoundaryReceipt `json:"boundary"`
	BoundarySHA256   string                                `json:"boundarySha256"`
	Released         hostCaptureCheckpointReceipt          `json:"released"`
}

// Native hold, TLS/parser acknowledgments and the original publication tickets
// stay owned through the actual boundary commit. Release is separately durable:
// an expired/cancelled/unknown gate can never turn this into a positive proof.
func (n *Netplane) checkpointHostAttemptRecording(ctx context.Context, workspace, bindingID, phase string, recording store.NetworkRecordingDocument, revision *int64) (result store.NetworkRecordingBoundaryReceipt, handled bool, err error) {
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
	checkpointID := store.ID("checkpoint")
	budgets := iossimcapture.CheckpointBudgets{HeldBytes: uint64(n.captureMemory.workspaceLimit), Sources: recordingCheckpointSourceLimit, DurationNanos: uint64(5 * time.Second)}
	begin, err := n.beginHostCaptureCheckpoint(ctx, s, checkpointID, budgets)
	if err != nil {
		return result, true, err
	}
	if begin.Outcome != "completed" {
		return result, true, errors.New("NETWORK_RECORDING_CHECKPOINT_BEGIN_UNCONFIRMED")
	}
	// Historical journal catch-up, verification and begin admission precede the native IO hold.
	// Bound local held work separately; the native five-second deadline and
	// the current-hold and release checks still enforce the actual source window.
	holdCtx, stopHold := context.WithTimeout(ctx, 5*time.Second)
	defer stopHold()
	var leases []recordingHostInputLease
	releaseDispatched := false
	defer func() {
		for _, input := range leases {
			input.releaseCut()
		}
		if !releaseDispatched {
			cleanup, cancel := capturePersistence(ctx)
			defer cancel()
			_, cancelErr := n.cancelHostCaptureCheckpoint(cleanup, s, checkpointID, "recording boundary was not released")
			err = errors.Join(err, cancelErr)
		}
	}()
	cut, err := n.awaitRecordingHostProducer(holdCtx, s, checkpointID)
	if err != nil {
		return result, true, err
	}
	prefix, owned, err := n.prepareRecordingHostPrefix(holdCtx, s, info, cut)
	leases = owned
	if err != nil {
		return result, true, err
	}
	prefix.Phase, prefix.RecordingID = phase, recording.RecordingID
	bound, err := evidence.MetadataSizeBound(prefix)
	if err != nil {
		return result, true, err
	}
	if !n.captureMemory.acquire(workspace, int(bound)) {
		return result, true, errors.New("NETWORK_RECORDING_PREFIX_MEMORY_BUDGET")
	}
	defer n.captureMemory.release(workspace, int(bound))
	raw, err := json.Marshal(prefix)
	if err != nil {
		return result, true, err
	}
	item, releasePrefix, err := n.Evidence.PutPinned(holdCtx, workspace, "network_recording_input_prefix", raw)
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
	current, err := n.readHostCaptureCheckpointReceipt(holdCtx, s, checkpointID)
	if err != nil || current.ReleaseState != "held" || current.ProducerReceiptSHA256 != cut.ProducerReceiptSHA256 {
		return result, true, errors.Join(err, errors.New("NETWORK_RECORDING_NATIVE_HOLD_CHANGED"))
	}
	if err = revalidateRecordingHostInputs(leases); err != nil {
		return result, true, err
	}
	unlock := n.lockHostCapture(cut.CaptureID)
	guards, guardErr := n.recordingHostSourceGuards(holdCtx, s, info, cut)
	if guardErr == nil {
		var releaseBoundary func()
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
	// owner observation proves these same leases remained valid across commit;
	// an expired/invalidated lease leaves the committed boundary unconfirmed.
	if err = revalidateRecordingHostInputs(leases); err != nil {
		return result, true, err
	}
	commitHash, err := recordingHostReceiptHash(result)
	if err != nil {
		return result, true, err
	}
	releaseCtx, cancelRelease := capturePersistence(ctx)
	defer cancelRelease()
	releaseDispatched = true
	_, err = n.releaseHostCaptureCheckpoint(releaseCtx, s, checkpointID, iossimcapture.CheckpointExpected{
		CutEpoch: cut.CutEpoch, RosterSHA256: cut.RosterSHA256, ProducerReceiptSHA256: cut.ProducerReceiptSHA256}, commitHash)
	// Resume TLS input before any later operation can await responses. Native
	// release failures keep their original control owner; never send it again.
	for _, input := range leases {
		input.releaseCut()
	}
	if err != nil {
		return result, true, err
	}
	released, err := n.readHostCaptureCheckpointReceipt(releaseCtx, s, checkpointID)
	if err != nil || released.ReleaseState != "released" || released.HostCommitReceiptSHA256 != commitHash {
		return result, true, errors.Join(err, errors.New("NETWORK_RECORDING_CHECKPOINT_RELEASE_UNCONFIRMED"))
	}
	return n.publishRecordingHostRelease(releaseCtx, workspace, bindingID, item.EvidenceID, phase, result, commitHash, released)
}

func (n *Netplane) publishRecordingHostRelease(ctx context.Context, workspace, bindingID, prefixID, phase string, boundary store.NetworkRecordingBoundaryReceipt, hash string, released hostCaptureCheckpointReceipt) (store.NetworkRecordingBoundaryReceipt, bool, error) {
	proof := recordingHostBoundaryRelease{Contract: recordingHostPrefixContract, Phase: phase, PrefixEvidenceID: prefixID, Boundary: boundary, BoundarySHA256: hash, Released: released}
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
	items, release, err := n.Evidence.PutStagePinned(ctx, workspace, []evidence.StageWrite{{Kind: "network_recording_boundary_release", Body: raw}},
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			current.EvidenceRefs = append(current.EvidenceRefs, items[0].EvidenceID)
			current.EvidenceRefs = append(current.EvidenceRefs, released.EvidenceRefs...)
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

func (n *Netplane) prepareRecordingRetiredHost(ctx context.Context, s Session, binding contracts.Binding, producer hostCaptureCheckpointReceipt, domain *recordingHostInputDomain, through int64) error {
	record, err := n.DB.NetworkTCPHostReceipt(ctx, s.WorkspaceID, binding.BindingID, domain.Native.ConnectionID, through)
	if err != nil || record == nil {
		return err
	}
	host, err := n.verifyTCPHostReceipt(ctx, s.WorkspaceID, *record)
	if err != nil || host.RetiredInput == nil {
		return err
	}
	capture, owned, err := n.hostCaptureSourceForTransport(ctx, s.WorkspaceID, binding, nil, host.TunnelID, domain.Native.ConnectionID)
	if err != nil {
		return err
	}
	if !owned || capture != producer.CaptureID {
		return errors.New("NETWORK_RECORDING_RETIRED_SOURCE_ASSOCIATION_CHANGED")
	}
	return attachRecordingRetiredHost(s.WorkspaceID, binding, producer, domain, *record, host)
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
