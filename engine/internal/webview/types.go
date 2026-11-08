// Package webview owns App-bound debug protocol sessions, never device leases
// or a second input journal. Authority.Input calls Execute only after admitting
// and durably recording the exact command in its existing device lane.
package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

const MaxElements = 1000

type Scope struct {
	WorkspaceID string `json:"workspaceId"`
	HoldID      string `json:"holdId"`
	AttemptID   string `json:"attemptId,omitempty"`
	OwnerID     string `json:"ownerId"`
	OwnerScope  string `json:"ownerScope"`
	App         string `json:"app"`
	DebugPort   int    `json:"-"` // Declared App debugger route; adapters verify its actual OS owner.
}

type Target = contracts.WebTarget

// NativeAnchor proves App/session/holder/input-generation facts for DOM work.
// It contains no hierarchy, pixels or native target binding and cannot grant
// coordinate or native element input. Authority is its only producer.
type NativeAnchor struct {
	AnchorID           string                      `json:"anchorId"`
	WorkspaceID        string                      `json:"workspaceId"`
	HoldID             string                      `json:"holdId"`
	OwnerID            string                      `json:"ownerId"`
	DeviceID           string                      `json:"deviceId"`
	Epoch              string                      `json:"epoch"`
	SessionID          string                      `json:"sessionId"`
	AppContext         string                      `json:"appContext"`
	Origin             contracts.ObservationOrigin `json:"origin"`
	StudioInstanceID   string                      `json:"studioInstanceId"`
	StudioMonotonicEnd int64                       `json:"studioMonotonicEnd"`
	InputStateHash     string                      `json:"inputStateHash"`
	EvidenceRef        string                      `json:"evidenceRef,omitempty"`
}

func IsInput(operation string) bool {
	return operation == "web.click" || operation == "web.fill" || operation == "web.scroll"
}

// Owner is a fresh OS process/socket identity. Equality must not be based only
// on an App name, a reusable PID, or a URL supplied by the debug endpoint.
type Owner struct {
	App          string `json:"app"`
	ProcessID    string `json:"processId"`
	ProcessStart string `json:"processStart"`
	Proof        string `json:"proof"`
}

// Inventory carries the owner verified around this exact target read and its
// private attachment descriptors. Manager selects and attaches from one fresh
// inventory while holding the browser owner lock, then verifies the owner after
// document/root resolution. An inventory is never retained across operations.
type Inventory struct {
	Owner   Owner
	Targets []Target
	browser Browser
	attach  func(context.Context, string) (Page, error)
}

func (i Inventory) attachPage(ctx context.Context, browser Browser, id string) (Page, error) {
	if i.browser != browser || i.attach == nil {
		return nil, errors.New("WEBVIEW_TARGET_NOT_OWNED")
	}
	return i.attach(ctx, id)
}

type Root = contracts.WebRoot
type Binding = contracts.WebBinding
type BindRequest = contracts.WebBindRequest
type SelectorStep = contracts.WebSelectorStep
type Selector = contracts.WebSelector
type Box = contracts.WebBox
type Element = contracts.WebElement
type Inspection = contracts.WebInspection
type InspectRequest = contracts.WebInspectRequest
type Action = contracts.WebAction

// Page.Call sends at most once. Implementations return a DispatchError whose
// Sent bit is conservative at the actual wire-send boundary. There is no retry.
// The returned raw value is the protocol method's result (without its envelope).
type Page interface {
	Call(context.Context, string, map[string]any, bool) (json.RawMessage, error)
	FrameDocument(context.Context, string) (FrameDocument, error)
	ValidateFrame(context.Context, string, FrameDocument) error
	Close() error
}

// A frame is reached through its retained owner node in an already App-owned
// page. Protocol frame/context identity selects its document, never its URL or
// a new debugger inventory entry. Page may route to an attached iframe session.
type FrameDocument struct {
	Page                                    Page
	ObjectID, FrameID, ContextID, SessionID string
}

type Browser interface {
	Verify(context.Context) (Owner, error)
	Targets(context.Context) (Inventory, error)
	// Attach consumes this browser's inventory within the same synchronous
	// read/bind while the caller holds the browser owner mutex. The caller must
	// freshly Verify the owner after attachment and document/root resolution
	// before publishing a binding. Never persist or reuse it across operations.
	Attach(context.Context, Inventory, string) (Page, error)
	Close() error
}

// Resources writes the plan before an adapter creates a forwarding rule, and
// records its exact closure. It does not grant device control.
type Resources interface {
	Prepare(context.Context, string, map[string]any) (string, error)
	Closed(context.Context, string, string) error
}

type Adapter interface {
	Open(context.Context, contracts.Device, string, Options, Resources) (Browser, error)
}

type Options struct{ DebugPort int }

// A complete platform inventory found no App-owned debugger yet. This is an
// empty discovery result, never a transport/permission/owner-validation error.
var ErrNoTargets = errors.New("WEBVIEW_NO_TARGETS")

type DispatchError struct {
	Sent  bool
	Code  string
	Cause error
}

func (e *DispatchError) Error() string { return e.Code }
func (e *DispatchError) Unwrap() error { return e.Cause }

func WasSent(err error) bool {
	var dispatched *DispatchError
	return errors.As(err, &dispatched) && dispatched.Sent
}
