package netplane

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

// Native termination describes the original callback lifecycle only. In
// particular, Terminal may retain read_error, local_cancel or unfinished; it
// does not assert that TLS, an HTTP request, or its capture is complete.
type hostRecordingNativeSource struct {
	ConnectionID, ReservationID   string
	SourceEpoch, AdmissionOrdinal uint64
	Selected, Connected, Closed   hostCaptureTCPEventRef
	Current                       *hostCaptureCheckpointSource
	Terminal                      *hostCaptureTCPTerminal
	PreCarrier                    *hostRecordingPreCarrierTerminal
	ReservationTerminal           *hostRecordingReservationTerminal
	EvidenceRefs                  []string
}

type hostRecordingNativeBirth struct {
	reservation string
	epoch       uint64
	ordinal     uint64
	sequence    uint64
}

// History bookkeeping shares the capture memory pool with decoded journal
// pages, which already own the event payloads. Reserve per admitted source
// for the indexes, generated event references and derived native proof, not
// a slot in the extension's live roster. The caller owns the reservation
// until it finishes using these facts.
type recordingNativeHistoryBudget struct {
	pool      *captureMemory
	workspace string
	pages     *hostCaptureReceiptPages
	charged   int
}

func (n *Netplane) recordingNativeHistory(ctx context.Context, workspace string) recordingNativeHistoryBudget {
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	return recordingNativeHistoryBudget{pool: n.captureMemory, workspace: workspace, pages: pages}
}

func (b *recordingNativeHistoryBudget) reserveSource() error {
	const sourceBookkeepingBytes = 4 << 10
	return b.reserve(sourceBookkeepingBytes)
}

func (b *recordingNativeHistoryBudget) reserve(size int) error {
	if !acquireRecordingMemory(b.pool, b.workspace, size, b.pages) {
		return errors.New("HOST_RECORDING_NATIVE_HISTORY_MEMORY_BUDGET")
	}
	b.charged += size
	return nil
}

func (b *recordingNativeHistoryBudget) close() {
	b.pool.release(b.workspace, b.charged)
	b.charged = 0
}

type recordingNativeConnection struct {
	selected, connected, closed iossimcapture.Event
}

func hostRecordingBirth(event iossimcapture.Event) (hostRecordingNativeBirth, error) {
	reservation, err := nativeCheckpointString(event, "reservationID")
	if err != nil {
		return hostRecordingNativeBirth{}, err
	}
	epoch, err := nativeCheckpointUint(event, "sourceEpoch")
	if err != nil {
		return hostRecordingNativeBirth{}, err
	}
	ordinal, err := nativeCheckpointUint(event, "admissionOrdinal")
	if err != nil {
		return hostRecordingNativeBirth{}, err
	}
	if reservation == "" || epoch == 0 || ordinal == 0 {
		return hostRecordingNativeBirth{}, errors.New("HOST_RECORDING_NATIVE_BIRTH_MISSING")
	}
	return hostRecordingNativeBirth{reservation: reservation, epoch: epoch, ordinal: ordinal, sequence: event.Sequence}, nil
}

func (b hostRecordingNativeBirth) matches(other hostRecordingNativeBirth) bool {
	return b.reservation == other.reservation && b.epoch == other.epoch && b.ordinal == other.ordinal
}

// The caller owns the recording boundary and must check native held status
// again before publishing it. This reader takes no IPC/control action: its
// current view is the supplied held receipt plus the locked original cursor.
func (n *Netplane) hostRecordingSourceInventory(ctx context.Context, s Session, cut hostCaptureCheckpointReceipt, history *recordingNativeHistoryBudget) ([]hostRecordingNativeSource, error) {
	timing := recordingHostTiming(ctx)
	timing.setInventoryStage("owner")
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, err := n.hostCaptureCheckpointRecordLocked(ctx, s)
	if err != nil {
		return nil, err
	}
	cursor := r.SourceCursor
	if len(cut.Sources) > recordingCheckpointHeldSourceLimit {
		return nil, errors.New("HOST_RECORDING_NATIVE_HELD_SOURCE_CAPACITY")
	}
	if cut.WorkspaceID != r.WorkspaceID || cut.CaptureID != r.ID || cut.SessionID != r.SessionID || cut.DeviceID != r.DeviceID || cut.Generation != r.Configuration.Generation ||
		cut.SourceOperationID != r.SourceOperationID || cut.SourceCursorID != hostCaptureCursorID(&r) || cut.JournalID != cursor.JournalID || cut.BuildIdentity != r.Component.Identity || cut.Registry != r.Registry ||
		cursor.BuildIdentity != r.Component.Identity || cursor.LostEvents || r.LostEvents || cursor.After < cut.SealSequence || cut.CutEpoch == 0 || cut.NextEpoch != cut.CutEpoch+1 || cut.MarkerOrdinal == 0 ||
		cut.HistoryThrough >= cut.Started.Sequence || cut.HistoryThrough+1 != cut.Started.Sequence || cut.Started.Sequence >= cut.SealSequence || cut.SealSequence != cut.Sealed.Sequence ||
		cut.ReleaseState != "held" || cut.Released.EventID != "" || len(cut.SourceReleases) != 0 || r.Pending != "" {
		return nil, errors.New("HOST_RECORDING_NATIVE_CUT_OWNER_OR_HOLD_CHANGED")
	}
	if err = hostCaptureStatusOwner(r, cut.CurrentStatus); err != nil {
		return nil, err
	}
	status := cut.CurrentStatus.Checkpoint
	if status == nil || status.Contract != iossimcapture.CheckpointContract || status.CheckpointID != cut.CheckpointID || status.CheckpointState != "producer_ready" || status.ReleaseState != "held" || status.CutEpoch != cut.CutEpoch || status.NextEpoch != cut.NextEpoch ||
		status.MarkerOrdinal != cut.MarkerOrdinal || status.SealSequence != cut.SealSequence || status.DeadlineMonotonicNanos != cut.DeadlineMonotonicNanos || status.RosterSHA256 != cut.RosterSHA256 || status.ProducerReceiptSHA256 != cut.ProducerReceiptSHA256 || status.SourceCount != uint64(len(cut.Sources)) ||
		cut.CurrentStatus.BuildIdentity != r.Component.Identity || !cut.CurrentStatus.EntryPresent || cut.CurrentStatus.EntryState != "active" || !cut.CurrentStatus.Enabled || cut.CurrentStatus.Status != 3 {
		return nil, errors.New("HOST_RECORDING_NATIVE_HELD_RECEIPT_REQUIRED")
	}
	binding, err := n.hostCaptureBirthBinding(ctx, hostCaptureLiveReadOwner(&r))
	if err != nil {
		return nil, err
	}
	if binding.BindingID != cut.BindingID || binding.Revision != cut.RulesGeneration {
		return nil, errors.New("HOST_RECORDING_NATIVE_BIRTH_BINDING_CHANGED")
	}
	add, err := n.hostCaptureOriginalAddReceipt(&r)
	if err != nil {
		return nil, err
	}
	if captureHash(add) != captureHash(cut.SourceOperation) {
		return nil, errors.New("HOST_RECORDING_NATIVE_ORIGINAL_ADD_CHANGED")
	}
	var begin hostCaptureCheckpointControlReceipt
	if _, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", hostCaptureCheckpointOperationID(&r, cut.CheckpointID, "checkpoint-begin"), r.WorkspaceID, &begin); err != nil {
		return nil, err
	}
	if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(&r), begin); err != nil {
		return nil, err
	}
	if begin.Outcome != "completed" || captureHash(begin) != captureHash(cut.Begin) {
		return nil, errors.New("HOST_RECORDING_NATIVE_ORIGINAL_BEGIN_CHANGED")
	}
	timing.setInventoryStage("roster")
	// The live receipt already read these immutable events, verified the
	// producer seal and checked the history of every original read/send.
	// Reuse that roster only while the exact journal index still names the
	// same marker and settled rows and contains no release.
	refs, ok := cursor.Checkpoints[cut.CheckpointID]
	if !ok || refs.Started != cut.Started || refs.Sealed != cut.Sealed || refs.Released.EventID != "" || len(refs.SourceReleases) != 0 || len(refs.Roster) != len(cut.Sources) || len(refs.Sources) != len(cut.Sources) {
		return nil, errors.New("HOST_RECORDING_NATIVE_SEAL_INDEX_CHANGED")
	}
	roster := make(map[string]hostCaptureCheckpointSource, len(cut.Sources))
	for i, source := range cut.Sources {
		if refs.Roster[i] != source.Marker || refs.Sources[i] != source.Settled {
			return nil, errors.New("HOST_RECORDING_NATIVE_SEALED_ROSTER_CHANGED")
		}
		roster[source.ConnectionID] = source
	}
	timing.setInventoryStage("selected")
	selected, preCarrier, reservationTerminals, err := n.hostRecordingNativeSelected(ctx, hostCaptureLiveReadOwner(&r), cut, history)
	if err != nil {
		return nil, err
	}
	timing.setInventoryStage("terminal_domains")
	if timing != nil {
		timing.inventoryTotal = len(selected) + len(reservationTerminals)
	}
	result := make([]hostRecordingNativeSource, 0, len(selected)+len(reservationTerminals))
	seen := make(map[string]bool, len(roster))
	for connectionID, original := range selected {
		if timing != nil {
			timing.inventoryNativeID = connectionID
		}
		birth, err := hostRecordingBirth(original.selected)
		if err != nil {
			return nil, err
		}
		precut := birth.epoch <= cut.CutEpoch && birth.ordinal < cut.MarkerOrdinal
		future := birth.epoch >= cut.NextEpoch && birth.ordinal > cut.MarkerOrdinal
		if !precut && !future || precut && original.selected.Sequence > cut.SealSequence || future && original.selected.Sequence <= cut.HistoryThrough {
			return nil, errors.New("HOST_RECORDING_NATIVE_ADMISSION_CUT_CONTRADICTION")
		}
		if future {
			if timing != nil {
				timing.inventoryCompleted++
			}
			continue // positively identified next-epoch admission, not an ID heuristic
		}
		refs := cursor.TCPConnections[connectionID]
		entry := hostRecordingNativeSource{ConnectionID: connectionID, ReservationID: birth.reservation, SourceEpoch: birth.epoch, AdmissionOrdinal: birth.ordinal,
			Selected: refs.Selected, Connected: refs.Connected, Closed: refs.Closed}
		for _, ref := range []hostCaptureTCPEventRef{refs.Selected, refs.Connected, refs.Closed} {
			if ref.EvidenceID != "" {
				entry.EvidenceRefs = append(entry.EvidenceRefs, ref.EvidenceID)
			}
		}
		if source, ok := roster[connectionID]; ok {
			if source.ReservationID != birth.reservation || source.SourceEpoch != birth.epoch || source.AdmissionOrdinal != birth.ordinal || source.Selected != refs.Selected || source.Connected != refs.Connected {
				return nil, errors.New("HOST_RECORDING_NATIVE_HELD_SOURCE_CHANGED")
			}
			entry.Current = &source
			if refs.Closed.EventID != "" {
				entry.Terminal, err = n.hostCaptureCheckpointRequestTerminal(ctx, hostCaptureLiveReadOwner(&r), binding, source)
				if err != nil {
					return nil, err
				}
			}
			entry.EvidenceRefs = append(entry.EvidenceRefs, source.Marker.EvidenceID, source.Settled.EvidenceID)
			seen[connectionID] = true
		} else if terminal := preCarrier[connectionID]; terminal != nil {
			if refs.Connected.EventID != "" || refs.Closed != terminal.Closed || refs.Selected != terminal.Selected || terminal.Closed.Sequence > cut.HistoryThrough {
				return nil, errors.New("HOST_RECORDING_NATIVE_PRE_CARRIER_CUT_CHANGED")
			}
			entry.PreCarrier = terminal
			entry.EvidenceRefs = append(entry.EvidenceRefs, terminal.evidenceRefs()...)
		} else {
			// Only a real joined callback terminal before the marker can explain
			// absence from its roster. Disappearance or sourceState cannot.
			if refs.Connected.EventID == "" || refs.Closed.EventID == "" || refs.Selected.Sequence >= refs.Connected.Sequence || refs.Connected.Sequence >= refs.Closed.Sequence || refs.Closed.Sequence > cut.HistoryThrough {
				return nil, errors.New("HOST_RECORDING_NATIVE_ORIGINAL_TERMINAL_REQUIRED")
			}
			terminal, err := decodeHostCaptureTCPTerminal(hostCaptureLiveReadOwner(&r), *cursor, binding, connectionID, original.selected, original.connected, original.closed)
			if err != nil {
				return nil, err
			}
			if !terminal.CallbacksJoined || terminal.LostEvents {
				return nil, errors.New("HOST_RECORDING_NATIVE_CALLBACK_TERMINAL_UNCONFIRMED")
			}
			entry.Terminal = terminal
		}
		sort.Strings(entry.EvidenceRefs)
		entry.EvidenceRefs = slices.Compact(entry.EvidenceRefs)
		result = append(result, entry)
		if timing != nil {
			timing.inventoryCompleted++
		}
	}
	for connectionID, terminal := range reservationTerminals {
		if timing != nil {
			timing.inventoryNativeID = connectionID
		}
		entry := hostRecordingNativeSource{ConnectionID: connectionID, ReservationID: terminal.ReservationID, SourceEpoch: terminal.SourceEpoch, AdmissionOrdinal: terminal.AdmissionOrdinal, ReservationTerminal: terminal, EvidenceRefs: []string{terminal.Reserved.EvidenceID, terminal.Settled.EvidenceID}}
		if !verifyHostRecordingReservationTerminal(entry, cut) {
			return nil, errors.New("HOST_RECORDING_RESERVATION_CUT_CHANGED")
		}
		result = append(result, entry)
		if timing != nil {
			timing.inventoryCompleted++
		}
	}
	if len(seen) != len(roster) {
		return nil, errors.New("HOST_RECORDING_NATIVE_ROSTER_BIRTH_MISSING")
	}
	sort.Slice(result, func(i, j int) bool { return result[i].AdmissionOrdinal < result[j].AdmissionOrdinal })
	timing.setInventoryStage("complete")
	return result, nil
}

// Enumerate the complete journal prefix at the sealed cut, not the later
// cursor tail or just the active roster. Post-seal terminal/release proofs are
// checked separately for the exact sources that use them.
func (n *Netplane) hostRecordingNativeSelected(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt, history *recordingNativeHistoryBudget) (map[string]recordingNativeConnection, map[string]*hostRecordingPreCarrierTerminal, map[string]*hostRecordingReservationTerminal, error) {
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	preCarrier := hostRecordingPreCarrierHistory{}
	reservationHistory := hostRecordingReservationHistory{}
	reservationTerminals := map[string]*hostRecordingReservationTerminal{}
	reserved := make(map[string]hostRecordingNativeBirth)
	reservations := make(map[string]string)
	ordinals := make(map[uint64]string)
	lifecycle := make(map[string]hostCaptureTCPConnectionRefs)
	selected := make(map[string]recordingNativeConnection)
	var next uint64 = 1
	for _, page := range r.SourceCursor.SourcePages {
		if next > cut.SealSequence {
			break
		}
		if page.First != next || page.Through < page.First || page.Through > r.SourceCursor.After || page.EvidenceID == "" || !validLowerSHA256(page.SHA256) {
			return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_HISTORY_PAGE_MISSING")
		}
		verified, err := n.readHostCaptureSourcePage(ctx, r.WorkspaceID, page.EvidenceID)
		if err != nil {
			return nil, nil, nil, err
		}
		events, item := verified.events, verified.item
		if item.Hash != page.SHA256 || events[0].Sequence != page.First || events[len(events)-1].Sequence != page.Through {
			return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_HISTORY_PAGE_CHANGED")
		}
		var documents map[string]map[string]any
		if !verified.lifecycleDocsProven && (pages == nil || pages.lifecycleProofs[page.EvidenceID] != page) {
			documents = make(map[string]map[string]any, len(events))
		} else {
			pages.lifecycleProofHits++
		}
		for _, event := range events {
			if next > cut.SealSequence {
				break
			}
			if event.Sequence != next || event.Data["sessionID"] != r.SessionID || event.Data["captureID"] != r.ID || event.Data["generation"] != r.Configuration.Generation || event.Data["journalID"] != r.SourceCursor.JournalID ||
				event.Data["registryID"] != r.Registry.RegistryID || event.Data["registryEpoch"] != r.Registry.RegistryEpoch || event.Data["providerEpoch"] != r.Registry.ProviderEpoch || event.Data["buildIdentity"] != r.BuildIdentity ||
				event.Data["configurationHash"] != r.ConfigurationHash || event.Data["checkpointContract"] != iossimcapture.CheckpointContract {
				return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_HISTORY_OWNER_CHANGED")
			}
			next++
			name, _ := event.Data["event"].(string)
			if name == "source_reserved" {
				if err := history.reserveSource(); err != nil {
					return nil, nil, nil, err
				}
			}
			eventID := fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, r.SourceCursor.JournalID, event.Sequence)
			if err := reservationHistory.observe(event, eventID, item); err != nil {
				return nil, nil, nil, err
			}
			if err := preCarrier.observe(event, eventID, item); err != nil {
				return nil, nil, nil, err
			}
			if name != "source_reserved" && !recordingLifecycleEvent(name) {
				continue
			}
			connectionID, _ := event.Data["connectionID"].(string)
			if !nativeCaptureConnectionIDValid(connectionID) || event.Data["transport"] != "tcp" {
				return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_SOURCE_IDENTITY_MISSING")
			}
			birth, err := hostRecordingBirth(event)
			if err != nil {
				return nil, nil, nil, err
			}
			if name == "source_reserved" {
				if _, exists := reserved[connectionID]; exists {
					return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_RESERVATION_DUPLICATE")
				}
				if reservations[birth.reservation] != "" || ordinals[birth.ordinal] != "" {
					return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_ADMISSION_DUPLICATE")
				}
				reserved[connectionID], reservations[birth.reservation], ordinals[birth.ordinal] = birth, connectionID, connectionID
				continue
			}
			original, ok := reserved[connectionID]
			if !ok || !original.matches(birth) || original.sequence >= event.Sequence {
				return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_SOURCE_BIRTH_CHANGED")
			}
			if err = indexHostCaptureTCPEvent(&hostCaptureSourceCursor{TCPConnections: lifecycle}, connectionID, eventID, event, item); err != nil {
				return nil, nil, nil, err
			}
			if documents != nil {
				documents[eventID] = event.Data
			}
			rows := selected[connectionID]
			switch name {
			case "flow_selected":
				if err = hostCaptureFlowTarget(r.Configuration, event.Data); err != nil {
					return nil, nil, nil, err
				}
				rows.selected = event
			case "ingress_connected":
				rows.connected = event
			case "flow_closed":
				rows.closed = event
			}
			selected[connectionID] = rows
		}
		if err = n.DB.VerifyHostCaptureEventPage(ctx, r.WorkspaceID, documents); err != nil {
			return nil, nil, nil, err
		}
	}
	indexedAtSeal := 0
	for _, indexed := range r.SourceCursor.TCPConnections {
		if indexed.Selected.EventID != "" && indexed.Selected.Sequence <= cut.SealSequence {
			indexedAtSeal++
		}
	}
	if next-1 != cut.SealSequence || len(lifecycle) != indexedAtSeal {
		return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_HISTORY_INCOMPLETE")
	}
	for connectionID, birth := range reserved {
		precut := birth.epoch <= cut.CutEpoch && birth.ordinal < cut.MarkerOrdinal
		future := birth.epoch >= cut.NextEpoch && birth.ordinal > cut.MarkerOrdinal
		if !precut && !future || precut && birth.sequence > cut.SealSequence || future && birth.sequence <= cut.HistoryThrough {
			return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_RESERVATION_CUT_CONTRADICTION")
		}
		if precut && lifecycle[connectionID].Selected.EventID == "" {
			terminal := reservationHistory.terminals[connectionID]
			entry := hostRecordingNativeSource{ConnectionID: connectionID, ReservationID: birth.reservation, SourceEpoch: birth.epoch, AdmissionOrdinal: birth.ordinal, ReservationTerminal: terminal}
			if terminal != nil {
				entry.EvidenceRefs = []string{terminal.Reserved.EvidenceID, terminal.Settled.EvidenceID}
			}
			if !verifyHostRecordingReservationTerminal(entry, cut) {
				return nil, nil, nil, fmt.Errorf("HOST_RECORDING_NATIVE_RESERVED_SOURCE_UNRESOLVED:%s", connectionID)
			}
			if err := hostCaptureFlowTarget(r.Configuration, reservationHistory.sources[connectionID].event.Data); err != nil {
				return nil, nil, nil, err
			}
			reservationTerminals[connectionID] = terminal
		}
	}
	timing := recordingHostTiming(ctx)
	timing.setInventoryStage("selected_index_verification")
	if timing != nil {
		timing.inventoryTotal = len(lifecycle)
	}
	for connectionID, actual := range lifecycle {
		if timing != nil {
			timing.inventoryNativeID = connectionID
		}
		indexed, ok := r.SourceCursor.TCPConnections[connectionID]
		if indexed.Connected.Sequence > cut.SealSequence {
			indexed.Connected = hostCaptureTCPEventRef{}
		}
		if indexed.Closed.Sequence > cut.SealSequence {
			indexed.Closed = hostCaptureTCPEventRef{}
		}
		if !ok || indexed != actual {
			return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_LIFECYCLE_INDEX_CHANGED")
		}
		if actual.Connected.EventID != "" && actual.Connected.Sequence <= actual.Selected.Sequence ||
			actual.Closed.EventID != "" && (actual.Closed.Sequence <= actual.Selected.Sequence || actual.Connected.EventID != "" && actual.Closed.Sequence <= actual.Connected.Sequence) {
			return nil, nil, nil, errors.New("HOST_RECORDING_NATIVE_LIFECYCLE_ORDER_CHANGED")
		}
		if timing != nil {
			timing.inventoryCompleted++
		}
	}
	return selected, preCarrier.terminals, reservationTerminals, nil
}

func recordingLifecycleEvent(name string) bool {
	return name == "flow_selected" || name == "ingress_connected" || name == "flow_closed"
}
