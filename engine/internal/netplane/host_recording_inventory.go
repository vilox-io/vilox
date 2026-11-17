package netplane

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"dev.vilox/engine/internal/digest"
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
	charged   int
}

func (b *recordingNativeHistoryBudget) reserveSource() error {
	const sourceBookkeepingBytes = 4 << 10
	if !b.pool.acquire(b.workspace, sourceBookkeepingBytes) {
		return errors.New("HOST_RECORDING_NATIVE_HISTORY_MEMORY_BUDGET")
	}
	b.charged += sourceBookkeepingBytes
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
	roster, err := n.hostRecordingNativeRoster(ctx, hostCaptureLiveReadOwner(&r), cut)
	if err != nil {
		return nil, err
	}
	// Reprove pending read/send ownership and the precise marker-time native
	// roster from the raw journal, independently of the cursor's TCP index.
	proof := cut
	proof.EvidenceRefs = append([]string(nil), cut.EvidenceRefs...)
	timing.setInventoryStage("history")
	if err = n.verifyHostCaptureCheckpointHistory(ctx, hostCaptureLiveReadOwner(&r), &proof); err != nil {
		return nil, err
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
				entry.Terminal, err = n.hostCaptureCheckpointNaturalTerminal(ctx, hostCaptureLiveReadOwner(&r), binding, source)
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

func (n *Netplane) hostRecordingNativeRoster(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt) (map[string]hostCaptureCheckpointSource, error) {
	refs, ok := r.SourceCursor.Checkpoints[cut.CheckpointID]
	if !ok || refs.Started != cut.Started || refs.Sealed != cut.Sealed || refs.Released.EventID != "" || len(refs.SourceReleases) != 0 || len(refs.Roster) != len(cut.Sources) || len(refs.Sources) != len(cut.Sources) {
		return nil, errors.New("HOST_RECORDING_NATIVE_SEAL_INDEX_CHANGED")
	}
	started, err := n.loadHostCaptureCheckpointEvent(ctx, r, cut.Started, cut.CheckpointID, "checkpoint_started")
	if err != nil {
		return nil, err
	}
	sealed, err := n.loadHostCaptureCheckpointEvent(ctx, r, cut.Sealed, cut.CheckpointID, "checkpoint_sealed")
	if err != nil {
		return nil, err
	}
	for key, expected := range map[string]uint64{"cutEpoch": cut.CutEpoch, "nextEpoch": cut.NextEpoch, "markerOrdinal": cut.MarkerOrdinal, "journalHistoryThrough": cut.HistoryThrough, "deadlineMonotonicNanos": cut.DeadlineMonotonicNanos} {
		for _, event := range []iossimcapture.Event{started, sealed} {
			value, err := nativeCheckpointUint(event, key)
			if err != nil || value != expected {
				return nil, fmt.Errorf("HOST_RECORDING_NATIVE_SEAL_FIELD_CHANGED:%s", key)
			}
		}
	}
	count, err := nativeCheckpointUint(sealed, "sourceCount")
	if err != nil || count != uint64(len(cut.Sources)) {
		return nil, errors.New("HOST_RECORDING_NATIVE_SEAL_COUNT_CHANGED")
	}
	markers := append([]hostCaptureTCPEventRef(nil), refs.Roster...)
	settled := append([]hostCaptureTCPEventRef(nil), refs.Sources...)
	sort.Slice(markers, func(i, j int) bool { return markers[i].Sequence < markers[j].Sequence })
	sort.Slice(settled, func(i, j int) bool { return settled[i].Sequence < settled[j].Sequence })
	roster := make(map[string]hostCaptureCheckpointSource, len(cut.Sources))
	reservations := make(map[string]bool, len(cut.Sources))
	descriptors := make([]map[string]any, 0, len(cut.Sources))
	var previous uint64
	timing := recordingHostTiming(ctx)
	if timing != nil {
		timing.inventoryTotal = len(cut.Sources)
	}
	for i, original := range cut.Sources {
		if timing != nil {
			timing.inventoryNativeID = original.ConnectionID
		}
		source, descriptor, err := n.decodeHostCaptureCheckpointSource(ctx, r, cut.CheckpointID, cut.CutEpoch, cut.MarkerOrdinal, markers[i], settled[i], uint64(i))
		if err != nil {
			return nil, err
		}
		if source != original || !source.selectionAtCut(cut.HistoryThrough) || source.AdmissionOrdinal <= previous || reservations[source.ReservationID] || source.Marker.Sequence <= cut.Started.Sequence || source.Settled.Sequence >= cut.SealSequence {
			return nil, errors.New("HOST_RECORDING_NATIVE_SEALED_ROSTER_CHANGED")
		}
		if _, exists := roster[source.ConnectionID]; exists {
			return nil, errors.New("HOST_RECORDING_NATIVE_SEALED_SOURCE_DUPLICATE")
		}
		previous = source.AdmissionOrdinal
		reservations[source.ReservationID] = true
		roster[source.ConnectionID] = source
		descriptors = append(descriptors, descriptor)
		if timing != nil {
			timing.inventoryCompleted++
		}
	}
	raw, err := checkpointCanonical(descriptors)
	if err != nil {
		return nil, err
	}
	if digest.Hash(raw) != cut.RosterSHA256 || sealed.Data["rosterSha256"] != cut.RosterSHA256 {
		return nil, errors.New("HOST_RECORDING_NATIVE_ROSTER_HASH_CHANGED")
	}
	body := make(map[string]any)
	for _, key := range []string{"checkpointContract", "checkpointID", "cutEpoch", "nextEpoch", "markerOrdinal", "journalHistoryThrough", "sourceCount", "deadlineMonotonicNanos", "rosterSha256"} {
		value, ok := sealed.Data[key]
		if !ok {
			return nil, errors.New("HOST_RECORDING_NATIVE_SEAL_FIELD_MISSING")
		}
		body[key] = value
	}
	raw, err = checkpointCanonical(body)
	if err != nil {
		return nil, err
	}
	if digest.Hash(raw) != cut.ProducerReceiptSHA256 || sealed.Data["producerReceiptSha256"] != cut.ProducerReceiptSHA256 {
		return nil, errors.New("HOST_RECORDING_NATIVE_SEAL_HASH_CHANGED")
	}
	return roster, nil
}

// Enumerate the complete journal prefix at the sealed cut, not the later
// cursor tail or just the active roster. Post-seal terminal/release proofs are
// checked separately for the exact sources that use them.
func (n *Netplane) hostRecordingNativeSelected(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt, history *recordingNativeHistoryBudget) (map[string]recordingNativeConnection, map[string]*hostRecordingPreCarrierTerminal, map[string]*hostRecordingReservationTerminal, error) {
	preCarrier := hostRecordingPreCarrierHistory{}
	reservationHistory := hostRecordingReservationHistory{}
	reservationTerminals := map[string]*hostRecordingReservationTerminal{}
	reserved := make(map[string]hostRecordingNativeBirth)
	reservations := make(map[string]string)
	ordinals := make(map[uint64]string)
	lifecycle := make(map[string]hostCaptureTCPConnectionRefs)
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
			if name != "source_reserved" && name != "flow_selected" && name != "ingress_connected" && name != "flow_closed" {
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
			if name == "flow_selected" {
				if err = hostCaptureFlowTarget(r.Configuration, event.Data); err != nil {
					return nil, nil, nil, err
				}
			}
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
	timing.setInventoryStage("selected_original_rows")
	if timing != nil {
		timing.inventoryTotal = len(lifecycle)
	}
	selected := make(map[string]recordingNativeConnection, len(lifecycle))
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
		// Retain the rows already checked by the typed original reader. Proof
		// consumers must use these exact cut rows, not load a second snapshot.
		var original recordingNativeConnection
		for _, row := range [...]struct {
			ref   hostCaptureTCPEventRef
			event *iossimcapture.Event
		}{{actual.Selected, &original.selected}, {actual.Connected, &original.connected}, {actual.Closed, &original.closed}} {
			if row.ref.EventID != "" {
				event, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, row.ref)
				if err != nil {
					return nil, nil, nil, err
				}
				*row.event = event
			}
		}
		selected[connectionID] = original
		if timing != nil {
			timing.inventoryCompleted++
		}
	}
	return selected, preCarrier.terminals, reservationTerminals, nil
}
