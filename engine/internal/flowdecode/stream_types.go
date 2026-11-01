package flowdecode

import (
	"context"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

type StreamOpenRequest struct {
	FlowID        string `json:"flowId"`
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	DecoderID     string `json:"decoderId"`
	ContextID     string `json:"contextId,omitempty"`
}
type StreamSession struct {
	SessionID   string `json:"sessionId"`
	WorkspaceID string `json:"workspaceId"`
	PrincipalID string `json:"principalId"`
	StreamOpenRequest
	ManifestHash      string                     `json:"manifestHash,omitempty"`
	ContextHash       string                     `json:"contextHash"`
	ContextEvidenceID string                     `json:"contextEvidenceId,omitempty"`
	InitEvidenceID    string                     `json:"initEvidenceId"`
	ResourceID        string                     `json:"resourceId"`
	State             string                     `json:"state"`  // open, closed, unresolved
	Status            string                     `json:"status"` // decoded, partial
	SourceSequence    string                     `json:"sourceSequence"`
	OutputCount       int64                      `json:"outputCount"`
	Pending           bool                       `json:"pending"`
	Complete          bool                       `json:"complete"`
	Error             *contracts.FlowDecodeError `json:"error,omitempty"`
	CreatedAt         string                     `json:"createdAt"`
	ClosedAt          string                     `json:"closedAt,omitempty"`
}
type StreamReadRequest struct {
	SessionID string `json:"sessionId"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Wait      bool   `json:"wait,omitempty"`
}
type StreamRecord struct {
	Sequence          string                     `json:"sequence"`
	EvidenceID        string                     `json:"evidenceId"`
	Type              string                     `json:"type"`
	SourceSequence    string                     `json:"sourceSequence"`
	SourceEvidenceIDs []string                   `json:"sourceEvidenceIds"`
	Pending           bool                       `json:"pending"`
	Terminal          bool                       `json:"terminal"`
	Complete          bool                       `json:"complete"`
	Error             *contracts.FlowDecodeError `json:"error,omitempty"`
	Output            contracts.FlowDecodeOutput `json:"output"`
}
type StreamPage struct {
	Session       StreamSession  `json:"session"`
	Records       []StreamRecord `json:"records"`
	HighWatermark string         `json:"highWatermark"`
	NextCursor    string         `json:"nextCursor"`
	ResumeCursor  string         `json:"resumeCursor"`
}

type streamStored struct {
	StreamSession
	Flow              contracts.Flow                `json:"flow"`
	ProcessAttempted  bool                          `json:"processAttempted"`
	ProcessOwner      *devicestream.HostOwner       `json:"processOwner,omitempty"`
	SourceCursor      string                        `json:"sourceCursor"`
	PendingSource     *contracts.NetworkStreamChunk `json:"pendingSource,omitempty"`
	SourceEvidenceIDs []string                      `json:"sourceEvidenceIds"`
}
type streamEntry struct {
	// These admission locators never change. Lifecycle callers may read them
	// concurrently; data belongs exclusively to the Open/run producer.
	sessionID      string
	workspaceID    string
	principalID    string
	data           streamStored
	decoder        *extensions.DecoderStream
	life           context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	pins           []func()
	closeErr       error
	sources        map[string]contracts.EvidenceItem
	terminalStored bool
}

// FlowStreamService owns only decoder sessions. The netplane retains transport,
// chunk publication and source completeness; extensions retain process groups.
type FlowStreamService struct {
	db           *store.Store
	evidence     *evidence.Store
	net          *netplane.Netplane
	plugins      extensions.Manager
	life         context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	entries      map[string]*streamEntry
	closedOwners map[string]bool
	closing      bool
}

func NewFlowStreamService(db *store.Store, ev *evidence.Store, network *netplane.Netplane) *FlowStreamService {
	life, cancel := context.WithCancel(context.Background())
	return &FlowStreamService{db: db, evidence: ev, net: network, plugins: extensions.Manager{Root: db.Root, Kind: "cli"}, life: life, cancel: cancel, entries: map[string]*streamEntry{}, closedOwners: map[string]bool{}}
}
