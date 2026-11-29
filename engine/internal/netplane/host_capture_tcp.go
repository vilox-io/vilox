package netplane

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

const (
	hostCaptureTCPTerminalContract     = "mac_app_proxy_tcp_terminal_v1"
	hostCaptureSourceEventEvidenceKind = "host_capture_source_events"

	hostCaptureTCPRequestEOF         = "eof"
	hostCaptureTCPRequestReadError   = "read_error"
	hostCaptureTCPRequestLocalCancel = "local_cancel"
	hostCaptureTCPRequestUnfinished  = "unfinished"

	hostCaptureTCPTerminalSendNotStarted = "not_started"
	hostCaptureTCPTerminalSendCompleted  = "completed"
	hostCaptureTCPTerminalSendFailed     = "failed"
)

// These refs index the original provider journal rows. The rows remain the
// source of truth; the cursor never duplicates an outcome or byte fact.
type hostCaptureTCPEventRef struct {
	Sequence    uint64 `json:"sequence"`
	EventID     string `json:"eventID"`
	EvidenceID  string `json:"evidenceId"`
	SHA256      string `json:"sha256"`
	EventSHA256 string `json:"eventSha256"`
}

type hostCaptureTCPConnectionRefs struct {
	Selected  hostCaptureTCPEventRef `json:"selected"`
	Connected hostCaptureTCPEventRef `json:"connected"`
	Closed    hostCaptureTCPEventRef `json:"closed"`
}

// A Mac terminal is derived only from the exact provider journal rows selected
// by this connection. NW contentProcessed is represented as send completion;
// it is never called a remote TCP acknowledgement.
type hostCaptureTCPTerminal struct {
	WorkspaceID         string
	CaptureID           string
	SessionID           string
	DeviceID            string
	BindingID           string
	Generation          string
	OwnerScope          string
	OwnerID             string
	AttemptID           string
	RegistryID          string
	RegistryEpoch       string
	ProviderEpoch       string
	JournalID           string
	BuildIdentity       string
	ConnectionID        string
	ApplicationEndpoint string
	Protocol            string
	Selected            hostCaptureTCPEventRef
	Connected           hostCaptureTCPEventRef
	Closed              hostCaptureTCPEventRef

	InitialPrefixBytes            int64
	InitialPrefixSHA256           string
	ClientReadBytes               int64
	ClientObservedSHA256          string
	ClientSendCompletedBytes      int64
	ClientSendCompletedSHA256     string
	RequestStreamTerminal         string
	ClientTerminalSend            string
	ClientReadErrorDomain         string
	ClientReadErrorCode           int64
	ClientTerminalSendErrorDomain string
	ClientTerminalSendErrorCode   int64
	CallbacksJoined               bool
	LostEvents                    bool
}

// indexHostCaptureTCPEvent runs only after the generic source-event identity
// checks and adds immutable journal references. Current TCP lifecycle rows
// must carry the exact contract; old rows are source-invalid rather than a
// compatibility path. Unrelated or non-TCP events bypass this TCP index.
func indexHostCaptureTCPEvent(cursor *hostCaptureSourceCursor, connectionID, eventID string, event iossimcapture.Event, item contracts.EvidenceItem) error {
	if cursor == nil || !nativeCaptureConnectionIDValid(connectionID) || eventID == "" {
		return errors.New("HOST_CAPTURE_TCP_EVENT_IDENTITY_INVALID")
	}
	name, _ := event.Data["event"].(string)
	if name != "flow_selected" && name != "ingress_connected" && name != "flow_closed" {
		return nil
	}
	transport, ok := event.Data["transport"].(string)
	if !ok {
		return errors.New("HOST_CAPTURE_TCP_TRANSPORT_MISSING")
	}
	if transport != "tcp" {
		return nil
	}
	if event.Data["tcpTerminalContract"] != hostCaptureTCPTerminalContract {
		return errors.New("HOST_CAPTURE_TCP_CONTRACT_INVALID")
	}
	if item.WorkspaceID == "" || item.Kind != hostCaptureSourceEventEvidenceKind || item.EvidenceID == "" || !validLowerSHA256(item.Hash) {
		return errors.New("HOST_CAPTURE_TCP_EVENT_EVIDENCE_INVALID")
	}
	raw, err := event.MarshalJSON()
	if err != nil {
		return err
	}
	if cursor.TCPConnections == nil {
		cursor.TCPConnections = map[string]hostCaptureTCPConnectionRefs{}
	}
	refs := cursor.TCPConnections[connectionID]
	ref := hostCaptureTCPEventRef{Sequence: event.Sequence, EventID: eventID, EvidenceID: item.EvidenceID, SHA256: item.Hash, EventSHA256: digest.Hash(raw)}
	switch name {
	case "flow_selected":
		if refs.Selected.EventID != "" {
			return errors.New("HOST_CAPTURE_TCP_SELECTED_DUPLICATE")
		}
		refs.Selected = ref
	case "ingress_connected":
		if refs.Selected.EventID == "" || refs.Connected.EventID != "" {
			return errors.New("HOST_CAPTURE_TCP_CONNECTED_ORDER_INVALID")
		}
		refs.Connected = ref
	case "flow_closed":
		if refs.Selected.EventID == "" || refs.Closed.EventID != "" {
			return errors.New("HOST_CAPTURE_TCP_CLOSED_ORDER_INVALID")
		}
		refs.Closed = ref
	}
	cursor.TCPConnections[connectionID] = refs
	return nil
}

// hostCaptureTCPTerminalForBinding returns nil when this source did not index
// all three connection events. Invalid current-contract rows return an error so
// a corrupt receipt is not silently converted into a gap-clearing default.
func (n *Netplane) hostCaptureTCPTerminalForBinding(ctx context.Context, workspace string, binding contracts.Binding, captureID, connectionID string) (*hostCaptureTCPTerminal, error) {
	if workspace == "" || binding.BindingID == "" || captureID == "" || !nativeCaptureConnectionIDValid(connectionID) {
		return nil, errors.New("HOST_CAPTURE_TCP_TERMINAL_QUERY_INVALID")
	}
	var record hostCaptureRecord
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture", captureID, workspace, &record); err != nil {
		return nil, err
	}
	if record.ID != captureID || record.WorkspaceID != workspace || record.SessionID != binding.SessionID ||
		record.DeviceID != binding.DeviceID || record.Configuration.SessionID != binding.SessionID ||
		record.Configuration.CaptureID != captureID || record.Configuration.Generation != binding.BindingID {
		return nil, errors.New("HOST_CAPTURE_TCP_TERMINAL_OWNER_CHANGED")
	}
	var cursor hostCaptureSourceCursor
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", hostCaptureCursorID(&record), workspace, &cursor); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if cursor.SessionID != record.SessionID || cursor.CaptureID != record.ID || cursor.Generation != record.Configuration.Generation || cursor.JournalID == "" {
		return nil, errors.New("HOST_CAPTURE_TCP_CURSOR_OWNER_CHANGED")
	}
	refs, ok := cursor.TCPConnections[connectionID]
	if !ok || refs.Selected.EventID == "" || refs.Connected.EventID == "" || refs.Closed.EventID == "" {
		return nil, nil
	}
	if refs.Selected.Sequence >= refs.Connected.Sequence || refs.Connected.Sequence >= refs.Closed.Sequence || refs.Closed.Sequence > cursor.After {
		return nil, errors.New("HOST_CAPTURE_TCP_TERMINAL_ORDER_INVALID")
	}
	selected, err := n.loadHostCaptureTCPEvent(ctx, workspace, hostCaptureLiveReadOwner(&record), cursor.JournalID, refs.Selected)
	if err != nil {
		return nil, err
	}
	connected, err := n.loadHostCaptureTCPEvent(ctx, workspace, hostCaptureLiveReadOwner(&record), cursor.JournalID, refs.Connected)
	if err != nil {
		return nil, err
	}
	closed, err := n.loadHostCaptureTCPEvent(ctx, workspace, hostCaptureLiveReadOwner(&record), cursor.JournalID, refs.Closed)
	if err != nil {
		return nil, err
	}
	return decodeHostCaptureTCPTerminal(hostCaptureLiveReadOwner(&record), cursor, binding, connectionID, selected, connected, closed)
}

func (n *Netplane) loadHostCaptureTCPEvent(ctx context.Context, workspace string, record hostCaptureReadOwner, journalID string, ref hostCaptureTCPEventRef) (iossimcapture.Event, error) {
	if !validLowerSHA256(ref.SHA256) || !validLowerSHA256(ref.EventSHA256) {
		return iossimcapture.Event{}, errors.New("HOST_CAPTURE_TCP_EVENT_REFERENCE_CHANGED")
	}
	event, item, err := n.loadHostCaptureSourceEvent(ctx, workspace, record, journalID, ref.Sequence, ref.EventID, ref.EvidenceID)
	if err != nil {
		return event, err
	}
	raw, err := event.MarshalJSON()
	if err != nil {
		return event, err
	}
	if item.Hash != ref.SHA256 || digest.Hash(raw) != ref.EventSHA256 || event.Data["transport"] != "tcp" ||
		event.Data["tcpTerminalContract"] != hostCaptureTCPTerminalContract {
		return event, errors.New("HOST_CAPTURE_TCP_EVENT_EVIDENCE_INVALID")
	}
	return event, nil
}

// Scoped to one synchronous recording boundary, standalone receipt or
// historical window snapshot. Reuse decoded pages within a proof phase;
// individual reference and original event-document checks run at every use.
type hostCaptureReceiptPagesKey struct{}

type hostCaptureReceiptPage struct {
	item                contracts.EvidenceItem
	events              []iossimcapture.Event
	lifecycleDocsProven bool
	charge              int
	recent              *list.Element
}

type hostCaptureReceiptPages struct {
	pool                                    *captureMemory
	workspace                               string
	captureID, checkpointID, sourceCursorID string
	boundary                                *recordingHostBoundaryTiming
	pages                                   map[string]hostCaptureReceiptPage
	lifecycleProofs                         map[string]hostCaptureSourcePageRef
	lifecycleProofCharge                    int
	historyPrefix                           *hostCheckpointHistoryPrefix
	recency                                 list.List
	terminalReceipts                        *recordingTerminalReceipts
	charge, uniquePages, eventLoads, hits   int
	evictions                               int
	lifecycleProofHits                      int
	historyProofPages                       int
	readNs, decodeNs                        int64
}

func (p *hostCaptureReceiptPages) close() {
	p.releasePages()
	p.releaseHistoryPrefix()
	p.pool.release(p.workspace, p.lifecycleProofCharge)
	p.lifecycleProofs = nil
	p.lifecycleProofCharge = 0
	p.pages = nil
}

func (p *hostCaptureReceiptPages) releasePages() {
	clear(p.pages)
	p.recency.Init()
	p.pool.release(p.workspace, p.charge)
	p.charge = 0
}

// The same pool also serves the live streams producing the recording. Hold
// space for their chunk buffers while admitting rereadable journal pages and
// recording scratch, so a checkpoint cannot consume its own input evidence.
const recordingLiveCaptureHeadroom = 32 * contracts.NetworkStreamChunkBytes

// Cached decodes can be read again from their immutable evidence.
func (p *hostCaptureReceiptPages) yieldFor(size int) {
	for p.pool.available(p.workspace) < size {
		oldest := p.recency.Back()
		if oldest == nil {
			return
		}
		id := oldest.Value.(string)
		page := p.pages[id]
		delete(p.pages, id)
		p.recency.Remove(oldest)
		p.charge -= page.charge
		p.pool.release(p.workspace, page.charge)
		p.evictions++
	}
}

func acquireRecordingMemory(pool *captureMemory, workspace string, size int, pages *hostCaptureReceiptPages) bool {
	if pool.acquireWithHeadroom(workspace, size, recordingLiveCaptureHeadroom) {
		return true
	}
	if pages == nil || pages.pool != pool || pages.workspace != workspace || pages.charge == 0 {
		return false
	}
	pages.yieldFor(size + recordingLiveCaptureHeadroom)
	return pool.acquireWithHeadroom(workspace, size, recordingLiveCaptureHeadroom)
}

func (n *Netplane) readHostCaptureSourcePage(ctx context.Context, workspace, evidenceID string) (hostCaptureReceiptPage, error) {
	if err := ctx.Err(); err != nil {
		return hostCaptureReceiptPage{}, err
	}
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	if pages != nil {
		if pages.workspace != workspace {
			return hostCaptureReceiptPage{}, errors.New("HOST_CAPTURE_CHECKPOINT_PAGE_OWNER_CHANGED")
		}
		if page, ok := pages.pages[evidenceID]; ok {
			pages.hits++
			pages.recency.MoveToFront(page.recent)
			return page, nil
		}
	}
	started := time.Now()
	raw, item, release, err := n.Evidence.ReadOwned(ctx, evidenceID, workspace)
	if pages != nil {
		pages.readNs += time.Since(started).Nanoseconds()
	}
	if err != nil {
		return hostCaptureReceiptPage{}, err
	}
	defer release()
	charge := len(raw)
	page := hostCaptureReceiptPage{item: item}
	started = time.Now()
	decodeErr := contracts.DecodeJSON(raw, &page.events)
	if pages != nil {
		pages.decodeNs += time.Since(started).Nanoseconds()
	}
	valid := item.Kind == hostCaptureSourceEventEvidenceKind && digest.Hash(raw) == item.Hash && decodeErr == nil && len(page.events) > 0 && len(page.events) <= 128
	if !valid {
		return hostCaptureReceiptPage{}, errors.New("HOST_CAPTURE_EVENT_EVIDENCE_INVALID")
	}
	// The evidence read owns this page for validation. Charge the capture pool
	// only when retaining the verified decode for reuse across proof phases.
	if pages != nil && pages.pool.acquireWithHeadroom(workspace, charge, recordingLiveCaptureHeadroom) {
		page.charge = charge
		page.recent = pages.recency.PushFront(evidenceID)
		pages.charge += charge
		pages.uniquePages++
		pages.pages[evidenceID] = page
	}
	return page, nil
}

// One evidence object owns the exact native event array from a provider page.
// A reference selects its unique original sequence, never an inferred outcome.
func (n *Netplane) loadHostCaptureSourceEvent(ctx context.Context, workspace string, record hostCaptureReadOwner, journalID string, sequence uint64, eventID, evidenceID string) (iossimcapture.Event, contracts.EvidenceItem, error) {
	var event iossimcapture.Event
	if eventID != fmt.Sprintf("%s:%s:%s:%d", record.ID, record.Configuration.Generation, journalID, sequence) || evidenceID == "" {
		return event, contracts.EvidenceItem{}, errors.New("HOST_CAPTURE_EVENT_REFERENCE_CHANGED")
	}
	if pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages); pages != nil {
		pages.eventLoads++
	}
	page, err := n.readHostCaptureSourcePage(ctx, workspace, evidenceID)
	item := page.item
	if err != nil {
		return event, item, err
	}
	found := false
	for _, original := range page.events {
		if original.Sequence != sequence {
			continue
		}
		if found {
			return event, item, errors.New("HOST_CAPTURE_EVENT_EVIDENCE_INVALID")
		}
		event, found = original, true
	}
	if !found || event.Data["captureID"] != record.ID || event.Data["sessionID"] != record.SessionID ||
		event.Data["generation"] != record.Configuration.Generation || event.Data["journalID"] != journalID ||
		event.Data["registryID"] != record.Registry.RegistryID || event.Data["registryEpoch"] != record.Registry.RegistryEpoch ||
		event.Data["providerEpoch"] != record.Registry.ProviderEpoch || event.Data["buildIdentity"] != record.BuildIdentity ||
		event.Data["configurationHash"] != record.ConfigurationHash {
		return event, item, errors.New("HOST_CAPTURE_EVENT_EVIDENCE_INVALID")
	}
	if err := n.verifyHostCaptureEventDocument(ctx, workspace, eventID, event); err != nil {
		return event, item, err
	}
	return event, item, nil
}

func (n *Netplane) verifyHostCaptureEventDocument(ctx context.Context, workspace, eventID string, event iossimcapture.Event) error {
	var stored iossimcapture.Event
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture_event", eventID, workspace, &stored); err != nil {
		return err
	}
	if captureHash(stored.Data) != captureHash(event.Data) {
		return errors.New("HOST_CAPTURE_EVENT_CHANGED")
	}
	return nil
}

func decodeHostCaptureTCPTerminal(record hostCaptureReadOwner, cursor hostCaptureSourceCursor, binding contracts.Binding, connectionID string, selected, connected, closed iossimcapture.Event) (*hostCaptureTCPTerminal, error) {
	common := func(event iossimcapture.Event, name string) error {
		if event.Data["event"] != name || event.Data["connectionID"] != connectionID ||
			event.Data["sessionID"] != record.SessionID || event.Data["captureID"] != record.ID ||
			event.Data["generation"] != record.Configuration.Generation || event.Data["journalID"] != cursor.JournalID ||
			event.Data["registryID"] != record.Registry.RegistryID || event.Data["registryEpoch"] != record.Registry.RegistryEpoch ||
			event.Data["providerEpoch"] != record.Registry.ProviderEpoch ||
			event.Data["configurationHash"] != record.ConfigurationHash ||
			event.Data["tcpTerminalContract"] != hostCaptureTCPTerminalContract {
			return errors.New("HOST_CAPTURE_TCP_TERMINAL_IDENTITY_INVALID")
		}
		return nil
	}
	if err := common(selected, "flow_selected"); err != nil {
		return nil, err
	}
	if err := common(connected, "ingress_connected"); err != nil {
		return nil, err
	}
	if err := common(closed, "flow_closed"); err != nil {
		return nil, err
	}
	buildIdentity, ok := hostCaptureString(selected.Data, "buildIdentity")
	if !ok || buildIdentity == "" || buildIdentity != record.BuildIdentity {
		return nil, errors.New("HOST_CAPTURE_TCP_BUILD_IDENTITY_MISSING")
	}
	if cursor.BuildIdentity == "" || cursor.BuildIdentity != buildIdentity {
		return nil, errors.New("HOST_CAPTURE_TCP_BUILD_IDENTITY_CHANGED")
	}
	for _, event := range []iossimcapture.Event{connected, closed} {
		if event.Data["buildIdentity"] != buildIdentity {
			return nil, errors.New("HOST_CAPTURE_TCP_BUILD_IDENTITY_CHANGED")
		}
	}
	endpoint, ok := hostCaptureString(selected.Data, "applicationEndpoint")
	if !ok || endpoint == "" {
		return nil, errors.New("HOST_CAPTURE_TCP_ENDPOINT_MISSING")
	}
	for _, event := range []iossimcapture.Event{connected, closed} {
		if event.Data["applicationEndpoint"] != endpoint {
			return nil, errors.New("HOST_CAPTURE_TCP_ENDPOINT_CHANGED")
		}
	}
	protocol, ok := hostCaptureString(connected.Data, "protocol")
	if !ok || (protocol != "http" && protocol != "tls" && protocol != "opaque") {
		return nil, errors.New("HOST_CAPTURE_TCP_PROTOCOL_INVALID")
	}
	initialBytes, ok := hostCaptureInt64(connected.Data, "initialPrefixBytes")
	if !ok || initialBytes <= 0 {
		return nil, errors.New("HOST_CAPTURE_TCP_INITIAL_PREFIX_BYTES_MISSING")
	}
	initialSHA, ok := hostCaptureString(connected.Data, "initialPrefixSha256")
	if !ok || !validLowerSHA256(initialSHA) {
		return nil, errors.New("HOST_CAPTURE_TCP_INITIAL_PREFIX_HASH_MISSING")
	}
	readBytes, ok := hostCaptureInt64(closed.Data, "clientReadBytes")
	if !ok || readBytes < initialBytes {
		return nil, errors.New("HOST_CAPTURE_TCP_READ_BYTES_INVALID")
	}
	observedSHA, ok := hostCaptureString(closed.Data, "clientObservedSha256")
	if !ok || !validLowerSHA256(observedSHA) {
		return nil, errors.New("HOST_CAPTURE_TCP_OBSERVED_HASH_MISSING")
	}
	sentBytes, ok := hostCaptureInt64(closed.Data, "clientSendCompletedBytes")
	if !ok || sentBytes < 0 || sentBytes > readBytes {
		return nil, errors.New("HOST_CAPTURE_TCP_SEND_BYTES_INVALID")
	}
	sentSHA, ok := hostCaptureString(closed.Data, "clientSendCompletedSha256")
	if !ok || !validLowerSHA256(sentSHA) {
		return nil, errors.New("HOST_CAPTURE_TCP_SEND_HASH_MISSING")
	}
	terminal, ok := hostCaptureString(closed.Data, "requestStreamTerminal")
	if !ok || terminal != hostCaptureTCPRequestEOF && terminal != hostCaptureTCPRequestReadError &&
		terminal != hostCaptureTCPRequestLocalCancel && terminal != hostCaptureTCPRequestUnfinished {
		return nil, errors.New("HOST_CAPTURE_TCP_REQUEST_TERMINAL_INVALID")
	}
	sendTerminal, ok := hostCaptureString(closed.Data, "clientTerminalSend")
	if !ok || sendTerminal != hostCaptureTCPTerminalSendNotStarted &&
		sendTerminal != hostCaptureTCPTerminalSendCompleted && sendTerminal != hostCaptureTCPTerminalSendFailed {
		return nil, errors.New("HOST_CAPTURE_TCP_SEND_TERMINAL_INVALID")
	}
	joined, ok := hostCaptureBool(closed.Data, "callbacksJoined")
	if !ok {
		return nil, errors.New("HOST_CAPTURE_TCP_CALLBACK_STATE_MISSING")
	}
	readErrorDomain, ok := hostCaptureString(closed.Data, "clientReadErrorDomain")
	if !ok {
		return nil, errors.New("HOST_CAPTURE_TCP_READ_ERROR_DOMAIN_MISSING")
	}
	readErrorCode, ok := hostCaptureInt64(closed.Data, "clientReadErrorCode")
	if !ok {
		return nil, errors.New("HOST_CAPTURE_TCP_READ_ERROR_CODE_MISSING")
	}
	sendErrorDomain, ok := hostCaptureString(closed.Data, "clientTerminalSendErrorDomain")
	if !ok {
		return nil, errors.New("HOST_CAPTURE_TCP_SEND_ERROR_DOMAIN_MISSING")
	}
	sendErrorCode, ok := hostCaptureInt64(closed.Data, "clientTerminalSendErrorCode")
	if !ok {
		return nil, errors.New("HOST_CAPTURE_TCP_SEND_ERROR_CODE_MISSING")
	}
	return &hostCaptureTCPTerminal{
		WorkspaceID: record.WorkspaceID, CaptureID: record.ID, SessionID: record.SessionID,
		DeviceID: record.DeviceID, BindingID: record.Configuration.Generation,
		Generation: binding.Revision, OwnerScope: binding.OwnerScope, OwnerID: binding.OwnerID,
		AttemptID: binding.AttemptID, RegistryID: record.Registry.RegistryID,
		RegistryEpoch: record.Registry.RegistryEpoch, ProviderEpoch: record.Registry.ProviderEpoch,
		JournalID: cursor.JournalID, BuildIdentity: buildIdentity, ConnectionID: connectionID,
		ApplicationEndpoint: endpoint, Protocol: protocol,
		Selected:           cursor.TCPConnections[connectionID].Selected,
		Connected:          cursor.TCPConnections[connectionID].Connected,
		Closed:             cursor.TCPConnections[connectionID].Closed,
		InitialPrefixBytes: initialBytes, InitialPrefixSHA256: initialSHA,
		ClientReadBytes: readBytes, ClientObservedSHA256: observedSHA, ClientSendCompletedBytes: sentBytes, ClientSendCompletedSHA256: sentSHA,
		RequestStreamTerminal: terminal, ClientTerminalSend: sendTerminal,
		ClientReadErrorDomain: readErrorDomain, ClientReadErrorCode: readErrorCode,
		ClientTerminalSendErrorDomain: sendErrorDomain, ClientTerminalSendErrorCode: sendErrorCode,
		CallbacksJoined: joined, LostEvents: cursor.LostEvents,
	}, nil
}

// hostWireMatches is the Mac equivalent of the finite delivered-prefix fact.
// It intentionally proves only the directional source frontier. The existing
// HTTP parser proof must still establish request framing and publication.
func (t *hostCaptureTCPTerminal) hostWireMatches(receipt *tcpHostReceipt) bool {
	if !t.hostDeliveredPrefixMatches(receipt) ||
		!receipt.Wire.ReadEOF || receipt.Wire.ReadError != "" && receipt.http1RequestPrefixForHostTerminal() == nil {
		return false
	}
	return t.Protocol != "tls" || receipt.TLSHandshakeComplete && receipt.TLSRecordBoundaries
}

// A naturally ended native producer and the joined host receipt agree on every
// delivered byte. Protocol acceptance (HTTP framing or an initial TLS alert)
// remains a separate proof; matching bytes alone cannot exclude a request.
func (t *hostCaptureTCPTerminal) hostDeliveredPrefixMatches(receipt *tcpHostReceipt) bool {
	return t.hostPayloadPrefixMatches(receipt) && t.ClientTerminalSend == hostCaptureTCPTerminalSendCompleted &&
		t.ClientTerminalSendErrorDomain == "" && t.ClientTerminalSendErrorCode == 0
}

// Payload completion and the later zero-byte finalMessage are separate facts.
// This proves the complete naturally ended App byte domain reached the exact
// host reader; it proves neither host EOF nor a successful TCP half-close.
func (t *hostCaptureTCPTerminal) hostPayloadPrefixMatches(receipt *tcpHostReceipt) bool {
	if t == nil || receipt == nil || t.LostEvents || !t.CallbacksJoined ||
		t.RequestStreamTerminal != hostCaptureTCPRequestEOF ||
		t.ClientReadErrorDomain != "" || t.ClientReadErrorCode != 0 ||
		t.ClientReadBytes <= 0 || t.ClientReadBytes != t.ClientSendCompletedBytes ||
		!validLowerSHA256(t.ClientObservedSHA256) || t.ClientObservedSHA256 != t.ClientSendCompletedSHA256 ||
		receipt.WorkspaceID != t.WorkspaceID || receipt.SessionID != t.SessionID ||
		receipt.BindingID != t.BindingID || receipt.DeviceID != t.DeviceID ||
		receipt.Generation != t.Generation || receipt.OwnerScope != t.OwnerScope ||
		receipt.OwnerID != t.OwnerID || receipt.AttemptID != t.AttemptID ||
		receipt.ApplicationEndpoint != t.ApplicationEndpoint || receipt.OriginalDestination != "" ||
		receipt.NativeConnectionID != t.ConnectionID || receipt.Protocol != t.Protocol || receipt.Connect != nil ||
		receipt.Wire == nil || !receipt.Wire.Valid(tcpHostStreamProducer) ||
		receipt.Wire.ReadBytes != t.ClientSendCompletedBytes ||
		receipt.Wire.ReadSHA256 != t.ClientSendCompletedSHA256 ||
		t.InitialPrefixBytes <= 0 || t.InitialPrefixBytes > receipt.Wire.ReadBytes ||
		!validLowerSHA256(t.ClientSendCompletedSHA256) || !validLowerSHA256(t.InitialPrefixSHA256) {
		return false
	}
	return true
}

func hostCaptureString(data map[string]any, name string) (string, bool) {
	value, ok := data[name]
	if !ok {
		return "", false
	}
	result, ok := value.(string)
	return result, ok
}

func hostCaptureBool(data map[string]any, name string) (bool, bool) {
	value, ok := data[name]
	if !ok {
		return false, false
	}
	result, ok := value.(bool)
	return result, ok
}

func hostCaptureInt64(data map[string]any, name string) (int64, bool) {
	value, ok := data[name]
	if !ok {
		return 0, false
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	result, err := strconv.ParseInt(number.String(), 10, 64)
	return result, err == nil && strconv.FormatInt(result, 10) == number.String()
}

func validLowerSHA256(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}
