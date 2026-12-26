// Package webview owns App-bound debug protocol sessions, never device leases
// or a second input journal. Authority.Input calls Execute only after admitting
// and durably recording the exact command in its existing device lane.
package webview

import (
	"github.com/vilox-io/vilox/engine/contracts"

	dwebview "github.com/vilox-io/vilox-device/webview"
)

const MaxElements = 1000

type Scope struct {
	WorkspaceID string `json:"workspaceId"`
	HoldID      string `json:"holdId"`
	AttemptID   string `json:"attemptId,omitempty"`
	OwnerID     string `json:"ownerId"`
	OwnerScope  string `json:"ownerScope"`
	App         string `json:"app"`
	DebugPort   int    `json:"-"` // Declared App debugger route; adapters verify its foreground App.
}

type Target = dwebview.Target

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

// Inventory carries the targets for this exact read and its private attachment
// descriptors. An inventory is never retained across operations.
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

// The wire/debugger layer lives in vilox-device; adapters and this manager share
// the same types so an adapter-built browser attaches through these aliases.
type Page = dwebview.Page
type FrameDocument = dwebview.FrameDocument
type Inventory = dwebview.Inventory
type Browser = dwebview.Browser
type Adapter = dwebview.Adapter
type Options = dwebview.Options
type CDPPage = dwebview.CDPPage
type CDPBrowser = dwebview.CDPBrowser
type WebKitBrowser = dwebview.WebKitBrowser
type LinuxProcess = dwebview.LinuxProcess
type UnixSocket = dwebview.UnixSocket
type BrowserMember = dwebview.BrowserMember
type DispatchError = dwebview.DispatchError

var ErrNoTargets = dwebview.ErrNoTargets
var WasSent = dwebview.WasSent
var ValidApp = dwebview.ValidApp
var NewCDPPage = dwebview.NewCDPPage
var NewCDPBrowser = dwebview.NewCDPBrowser
var NewWebKitBrowser = dwebview.NewWebKitBrowser
var NewBrowserSet = dwebview.NewBrowserSet
var ProcessTable = dwebview.ProcessTable
var ProcessUID = dwebview.ProcessUID
var AndroidSockets = dwebview.AndroidSockets
var OwnsSocket = dwebview.OwnsSocket
var TCPListener = dwebview.TCPListener
