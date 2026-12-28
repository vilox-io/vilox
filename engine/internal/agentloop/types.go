package agentloop

import (
	"encoding/json"

	"github.com/vilox-io/vilox/engine/contracts"
)

const (
	StatusInput       = "input"
	StatusPlanning    = "planning"
	StatusToolCall    = "tool_call"
	StatusObserving   = "observing"
	StatusWaitingUser = "waiting_user"
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusCancelled   = "cancelled"
)

const (
	MessageUser      = "user"
	MessageAssistant = "assistant"
	MessageTool      = "tool"
	MessageSystem    = "system"
)

const (
	ApprovalInstallApp        = "install_app"
	ApprovalInstallCA         = "install_ca"
	ApprovalOccupancyConflict = "occupancy_conflict"
	ApprovalOverwriteCase     = "overwrite_case"
	ApprovalNewCase           = "new_case"
	ApprovalNewMock           = "new_mock"
	ApprovalAppAction         = "app_action"
)

const (
	OutcomeUnknown              = "unknown"
	OutcomeApplied              = "applied"
	OutcomeRejectedBeforeEffect = "rejected_before_effect"
)

type Target struct {
	AppID       string `json:"appId,omitempty"`
	WorkspaceID string `json:"workspaceId"`
	DeviceID    string `json:"deviceId,omitempty"`
	App         any    `json:"app,omitempty"`
}

type Session struct {
	Library          bool             `json:"library,omitempty"`
	Web              *webScreen       `json:"web,omitempty"`
	WebOwner         string           `json:"webOwner,omitempty"`
	WebPort          int              `json:"webPort,omitempty"`
	WebBoundarySeen  bool             `json:"webBoundarySeen,omitempty"`
	Archived         bool             `json:"archived,omitempty"`
	Turn             int              `json:"turn"`
	ModelCalls       []map[string]any `json:"modelCalls,omitempty"`
	LiveOnly         bool             `json:"liveOnly,omitempty"`
	Screen           *liveScreen      `json:"screen,omitempty"`
	MainConnectionID string           `json:"mainConnectionId,omitempty"`
	ID               string           `json:"id"`
	WorkspaceID      string           `json:"workspaceId"`
	Title            string           `json:"title,omitempty"`
	Status           string           `json:"status"`
	WaitingForInput  bool             `json:"waitingForInput,omitempty"`
	Target           Target           `json:"target"`
	StepBudget       int              `json:"stepBudget"`
	Step             int              `json:"step"`
	Messages         []Message        `json:"messages"`
	Calls            []ToolCall       `json:"calls"`
	Pending          *Approval        `json:"pending,omitempty"`
	OutcomeBlocked   bool             `json:"outcomeBlocked,omitempty"`
	Result           map[string]any   `json:"result,omitempty"`
	// LocalInputFields binds stable native control IDs to field names the
	// caller published in the task text. It is internal session state only:
	// projectSession strips it from anything leaving the engine.
	LocalInputFields map[string]string `json:"localInputFields,omitempty"`
	Error            string            `json:"error,omitempty"`
	CreatedAt        string            `json:"createdAt"`
	UpdatedAt        string            `json:"updatedAt"`
	Revision         int64             `json:"revision,omitempty"`

	DraftAvailability *contracts.AgentDraftAvailability `json:"draftAvailability,omitempty"`
}

type Message struct {
	Turn      int            `json:"turn"`
	ID        string         `json:"id"`
	Role      string         `json:"role"`
	Text      string         `json:"text,omitempty"`
	ToolCall  string         `json:"toolCallId,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
	CreatedAt string         `json:"createdAt"`
}

type observedText struct {
	CaptionClass string `json:"captionClass,omitempty"`
	Ref          int    `json:"ref,omitempty"`
	ID           string `json:"id"`
	Text         string `json:"text,omitempty"`
	Editable     bool   `json:"editable,omitempty"`
	Enabled      *bool  `json:"enabled,omitempty"`
	Visible      *bool  `json:"visible,omitempty"`
	Checked      *bool  `json:"checked,omitempty"`
}

type ToolCall struct {
	Turn      int             `json:"turn"`
	Observed  []observedText  `json:"observed,omitempty"`
	ID        string          `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
	Status    string          `json:"status"`
	Approval  string          `json:"approvalId,omitempty"`
	Scope     string          `json:"dataScope,omitempty"`
	Outcome   string          `json:"outcome,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	Evidence  []EvidenceRef   `json:"evidence,omitempty"`
	StartedAt string          `json:"startedAt,omitempty"`
	EndedAt   string          `json:"endedAt,omitempty"`
}

type EvidenceRef struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

type Approval struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Risk      string          `json:"risk,omitempty"`
	Reason    string          `json:"reason"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Internal  map[string]any  `json:"internal,omitempty"`
	Data      map[string]any  `json:"data,omitempty"`
	CreatedAt string          `json:"createdAt"`
}

type Action struct {
	Type   string          `json:"type"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Text   string          `json:"text,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

const (
	ActionTool = "tool"
	ActionAsk  = "ask"
	ActionDone = "done"
	ActionFail = "fail"
	ActionWait = "wait"
)
