// Package hub is the optional team service. It never acquires a local Engine
// device lease and never calls a provider or a native input endpoint.
package hub

import (
	"encoding/json"
	"time"
)

const Protocol = "vilox-hub/1"

type Config struct {
	Root             string `json:"root"`
	OwnerID          string `json:"ownerId"`
	OwnerToken       string `json:"ownerToken"`
	Schema           string `json:"schema"`
	Listen           string `json:"listen"`
	TLSCert          string `json:"tlsCert,omitempty"`
	TLSKey           string `json:"tlsKey,omitempty"`
	LeaseSeconds     int    `json:"leaseSeconds"`
	HeartbeatSeconds int    `json:"heartbeatSeconds"`
	MaxArtifactBytes int64  `json:"maxArtifactBytes"`
}

type Request struct {
	Protocol  string          `json:"protocol"`
	RequestID string          `json:"requestId"`
	Method    string          `json:"method"`
	TeamID    string          `json:"teamId,omitempty"`
	ProjectID string          `json:"projectId,omitempty"`
	Params    json.RawMessage `json:"params"`
}
type Response struct {
	Protocol  string          `json:"protocol"`
	RequestID string          `json:"requestId"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *Error          `json:"error,omitempty"`
}
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Category  string `json:"category"`
	Effect    string `json:"effect"`
	Retryable bool   `json:"retryable"`
}

func (e *Error) Error() string { return e.Code }
func fail(code string) error   { return &Error{Code: code, Message: code} }

type Device struct {
	HardwareID   string   `json:"hardwareId"`
	DeviceID     string   `json:"deviceId"`
	Platform     string   `json:"platform"`
	RuntimeKind  string   `json:"runtimeKind"`
	Capabilities []string `json:"capabilities"`
}

// DeviceInventory describes the last authenticated agent report. Freshness is
// a heartbeat fact; local Engine admission is still required for execution.
type DeviceInventory struct {
	Device   Device `json:"device"`
	AgentID  string `json:"agentId"`
	LastSeen int64  `json:"lastSeen"`
	Fresh    bool   `json:"fresh"`
	Busy     bool   `json:"busy"`
}
type Task struct {
	ID              string          `json:"taskId"`
	TeamID          string          `json:"teamId"`
	ProjectID       string          `json:"projectId"`
	CaseVersionID   string          `json:"caseVersionId"`
	Priority        int             `json:"priority"`
	Platform        string          `json:"platform,omitempty"`
	HardwareID      string          `json:"hardwareId,omitempty"`
	Capabilities    []string        `json:"capabilities"`
	State           string          `json:"state"`
	CreatedAt       int64           `json:"createdAt"`
	Lease           *Lease          `json:"lease,omitempty"`
	Outcome         string          `json:"outcome,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
	CancelRequested bool            `json:"cancelRequested,omitempty"`
}
type Lease struct {
	ID              string `json:"leaseId"`
	AgentID         string `json:"agentId"`
	HardwareID      string `json:"hardwareId"`
	DeviceID        string `json:"deviceId"`
	Platform        string `json:"platform"`
	RuntimeKind     string `json:"runtimeKind"`
	WorkspaceID     string `json:"workspaceId"`
	DefinitionHash  string `json:"definitionHash"`
	ExpiresAt       int64  `json:"expiresAt"`
	EngineRequestID string `json:"engineRequestId,omitempty"`
	RunID           string `json:"runId,omitempty"`
	CancelRequestID string `json:"cancelRequestId,omitempty"`
}
type Deployment struct {
	ProjectID      string `json:"projectId"`
	CaseVersionID  string `json:"caseVersionId"`
	WorkspaceID    string `json:"workspaceId"`
	DefinitionHash string `json:"definitionHash"`
}
type Member struct {
	PrincipalID string   `json:"principalId"`
	Role        string   `json:"role"`
	Projects    []string `json:"projects"`
}
type Version struct {
	ID          string `json:"versionId"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	SHA256      string `json:"sha256"`
	CreatedAt   int64  `json:"createdAt"`
	PublishedBy string `json:"publishedBy,omitempty"`
}
type Artifact struct {
	ID          string `json:"artifactId"`
	TaskID      string `json:"taskId"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Body        string `json:"body,omitempty"`
}
type Outbox struct {
	ID           string `json:"eventId"`
	ProjectID    string `json:"projectId"`
	Kind         string `json:"kind"`
	TaskID       string `json:"taskId,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	Acknowledged bool   `json:"acknowledged"`
	Task         *Task  `json:"task,omitempty"`
}
type principal struct{ id, kind, team string }
type clock func() time.Time
