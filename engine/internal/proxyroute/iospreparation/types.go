// Package iospreparation prepares an ordinary iOS App's capture environment.
// A proxy route, a certificate artifact and an installed profile are separate
// facts; none establishes target-App TLS acceptance or process isolation.
package iospreparation

import (
	"context"
	"encoding/json"
	"errors"
)

// Binding pins all mutable owners. ValidateLive must check these against the
// real NetworkSession, proxy listener/route, current Device and public CA.
type Binding struct {
	EngineInstance       string `json:"engineInstance"`
	WorkspaceID          string `json:"workspaceId"`
	SessionID            string `json:"sessionId"`
	ListenerID           string `json:"listenerId"`
	HostAddress          string `json:"hostAddress"`
	SessionGeneration    string `json:"sessionGeneration"`
	NetworkBindingID     string `json:"networkBindingId"`
	RouteID              string `json:"routeId"`
	DeviceID             string `json:"deviceId"`
	PlatformIdentity     string `json:"platformIdentity"`
	DebugTarget          string `json:"debugTarget"`
	BootIdentity         string `json:"bootIdentity"`
	ConnectionGeneration string `json:"connectionGeneration"`
	AppID                string `json:"appId"`
	RuntimeKind          string `json:"runtimeKind"`
	ProxyAddress         string `json:"proxyAddress"`
	CASHA256             string `json:"caSha256"`
}

// Proxies preserves the complete property-list dictionary, including disabled
// endpoints, PAC, SOCKS, bypass entries and unknown keys. null differs from {}.
type Service struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Interface      string          `json:"interface"`
	Enabled        bool            `json:"enabled"`
	ProxiesEnabled bool            `json:"proxiesEnabled"`
	Proxies        json.RawMessage `json:"proxies"`
	AppliedProxies json.RawMessage `json:"appliedProxies"`
}

// PrimaryRoute is a live per-family default route, read from the same dynamic
// store as effective proxies. PrimaryServices is its distinct sorted UUID index.
type PrimaryRoute struct {
	Family    string `json:"family"`
	ServiceID string `json:"serviceId"`
	Interface string `json:"interface"`
}

type Snapshot struct {
	HostID           string          `json:"hostId"`
	UID              uint32          `json:"uid"`
	SetID            string          `json:"setId"`
	Services         []Service       `json:"services"`
	PrimaryRoutes    []PrimaryRoute  `json:"primaryRoutes"`
	PrimaryServices  []string        `json:"primaryServices"`
	EffectiveProxies json.RawMessage `json:"effectiveProxies"`
}

type Change struct {
	ServiceID     string          `json:"serviceId"`
	BeforeEnabled bool            `json:"beforeEnabled"`
	Before        json.RawMessage `json:"before"`
	AfterEnabled  bool            `json:"afterEnabled"`
	After         json.RawMessage `json:"after"`
}

type Plan struct {
	ID          string        `json:"id"`
	Hash        string        `json:"hash"`
	CreatedAt   string        `json:"createdAt"`
	Binding     Binding       `json:"binding"`
	BindingHash string        `json:"bindingHash"`
	Scope       string        `json:"scope"` // shared-mac-host or physical-wifi-settings
	Original    Snapshot      `json:"original"`
	Changes     []Change      `json:"changes"`
	CADER       []byte        `json:"caDer"`
	Limitations []string      `json:"limitations"`
	Physical    *PhysicalPlan `json:"physical,omitempty"`
}

type Request struct {
	Binding    Binding
	ServiceIDs []string // explicit UUIDs, never display names or the first service
	CADER      []byte
}

type Authorization struct {
	PlanHash           string
	BindingHash        string
	SharedHostApproved bool
	ServiceIDs         []string
}

type Record struct {
	Plan             Plan                  `json:"plan"`
	State            string                `json:"state"`
	UpdatedAt        string                `json:"updatedAt"`
	ErrorCode        string                `json:"errorCode,omitempty"`
	Operation        string                `json:"operation,omitempty"`
	Readback         *Snapshot             `json:"readback,omitempty"`
	ProxyVerified    bool                  `json:"proxyVerified"`
	TrustVerified    bool                  `json:"trustVerified"`
	AppTLSVerified   bool                  `json:"appTlsVerified"`
	RestoreVerified  bool                  `json:"restoreVerified"`
	EndpointAddress  string                `json:"endpointAddress,omitempty"`
	Detached         bool                  `json:"detached,omitempty"`
	PhysicalReadback *PhysicalWiFiSnapshot `json:"physicalReadback,omitempty"`
	PhysicalPhase    *PhysicalPhaseState   `json:"physicalPhase,omitempty"`
}

type SessionPlatform interface {
	HasSessionAuthorization(Plan) bool
	SetSessionEndpoint(context.Context, Plan, Swap, string) (SwapReceipt, error)
}

// Swap is one transaction: compare pinned inventory/configuration under the
// platform preferences lock, stage every service, commit once and apply once.
// A transport error after invocation is unknown, never permission to replay.
type Swap struct {
	Expected Snapshot `json:"expected"`
	Changes  []Change `json:"changes"`
}
type SwapReceipt struct {
	Outcome string `json:"outcome"` // applied, rejected, unknown
	Code    string `json:"code,omitempty"`
}

type Platform interface {
	// True only for the actual system writer. Isolated fixtures declare false.
	SystemAuthorizationRequired() bool
	Read(context.Context) (Snapshot, error)
	Swap(context.Context, Swap) (SwapReceipt, error)
	QRCode(context.Context, string) ([]byte, error)
}

// Hooks are the integration boundary owned by the Engine authority. Claim must
// atomically pin the existing network owner and ResourceClosure BEFORE I/O.
// Publish mirrors the durable journal to that same resource; failure retains
// the lease. Cleanup validation must allow an ended session, while checking
// that the stored resource still belongs to this immutable plan.
type Hooks struct {
	ValidateLive    func(context.Context, Binding) error
	ValidateCleanup func(context.Context, Record) error
	Claim           func(context.Context, Record) error
	Publish         func(context.Context, Record) error
	// BeforeRestore checks component deployment/authorization before recording
	// a new restoration dispatch. It must not prompt or mutate configuration.
	BeforeRestore func(context.Context, Plan) error
}

var (
	ErrInvalid       = errors.New("IOS_PREPARATION_INVALID")
	ErrConflict      = errors.New("IOS_PREPARATION_CONFLICT")
	ErrLease         = errors.New("IOS_HOST_PROXY_LEASE_OCCUPIED")
	ErrUnknown       = errors.New("IOS_PREPARATION_UNCONFIRMED")
	ErrAuthorization = errors.New("IOS_PREPARATION_EXACT_AUTHORIZATION_REQUIRED")
)
