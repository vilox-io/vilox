package providers

import (
	"context"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// NetworkCapturePlan is the Engine's frozen native observation. Before a lost
// prepare is reconciled, PlanHash and ActualApps are absent; the requested AppIDs
// and endpoints still fix the only plan that status may discover. Native owns
// UID resolution and the opaque PlanHash. iOS instead freezes an explicit
// connection plan and has no AppIDs or App-scope application. UI execution
// sessions are unrelated to either capture source.
type NetworkCapturePlan struct {
	Platform                string
	Owner                   contracts.NativeNetworkCaptureOwner
	AppIDs                  []string
	PlanHash                string
	ActualApps              []contracts.NativeNetworkCaptureApp
	ProxyAddress            string
	DNSAddress              string
	CaptureHostAddresses    []string
	UnderlyingNetworkHandle string
	NetworkID               int64
	CarrierAddress          string
	CarrierToken            string
	IOSPacketTunnelPlan     *contracts.IOSPacketTunnelPlan
}

// NativeCaptureSourceIdentity names the configured executor incarnation. UI
// sessions, host carriers, rule bindings and capture generations are not source
// identity. Android's provider validates every field against its preparation.
type NativeCaptureSourceIdentity struct {
	PreparationID, DeviceID, Platform, RuntimeKind, Hardware, Boot   string
	UserID, UID, PID, StartTicks, Endpoint, ArtifactHash, SignerHash string
	// iOS records the independently installed Agent/extension and actual
	// configuration epoch. The generic process fields still describe control;
	// they cannot stand in for a PacketTunnel extension incarnation.
	IOSPacketTunnel *contracts.IOSPacketTunnelSourceIdentity `json:"iosPacketTunnel,omitempty"`
}

// HarmonySimulatorInstance is the capture-relevant fact of one live emulator:
// its exact official instance UUID and owning host process. It is a discovery
// read, never a mutation; starting or stopping emulators stays with the user.
type HarmonySimulatorInstance struct {
	UUID    string
	HostPID int
}

// HarmonySimulatorInventoryProvider is an optional adapter capability. The
// macOS transparent capture of a Harmony simulator must freeze the exact VM
// host process, and that process identity is the inventory proof discovery
// already owns. Implementations return instances keyed by HDC target and must
// fail closed when the live process or its listener is ambiguous.
type HarmonySimulatorInventoryProvider interface {
	HarmonySimulatorInventory(context.Context) (map[string]HarmonySimulatorInstance, error)
}

// Identity is a pure read of the original source receipt. Verification also
// proves the current carrier reaches that same process; neither opens a session.
type NetworkCaptureSourceProvider interface {
	NetworkCaptureSourceIdentity(contracts.PreparationRecord) (NativeCaptureSourceIdentity, error)
	VerifyNetworkCaptureSource(context.Context, contracts.Device, contracts.PreparationRecord, contracts.PreparationRecord) (NativeCaptureSourceIdentity, error)
}

// NetworkCaptureAdapter is optional. Calls use an already prepared native
// carrier; no method implicitly opens consent UI or chains another method on
// the caller's behalf. Lost mutation replies are reconciled only by
// the owner issuing Status with that original request ID.
type NetworkCaptureAdapter interface {
	NetworkCapturePrepare(context.Context, contracts.Device, contracts.NativeNetworkCapturePrepareRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureConsent(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStart(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStatus(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStop(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureStopRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureEvents(context.Context, contracts.Device, contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error)
}

// NetworkCaptureReader cannot dispatch a capture mutation. A source observer
// owns only its temporary host carrier, never a preparation/Registry binding.
type NetworkCaptureReader interface {
	NetworkCaptureStatus(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureEvents(context.Context, contracts.Device, contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error)
}
type NetworkCaptureSourceObserver interface {
	NetworkCaptureReader
	Close() error
}

// On error, a nil observer may be returned only after every acquired host
// carrier has been closed and joined. If joining cannot finish, Open must not
// return and its caller's registered scope continues to fence host shutdown.
type NetworkCaptureSourceObserverProvider interface {
	OpenNetworkCaptureSourceObserver(context.Context, contracts.Device, contracts.PreparationRecord, NetworkCapturePlan) (NetworkCaptureSourceObserver, error)
}

// A source-fence carrier is private to one admitted source retirement. It is
// not a replacement execution binding and cannot open sessions or execute input.
type NetworkCaptureSourceCarrierAuthorization struct {
	CarrierID, RequestID, FenceRequestID, SourceResourceID string
	Owner                                                  contracts.NativeNetworkCaptureOwner
	PlanHash                                               string
}

type NetworkCaptureSourceCarrierObservation struct {
	CarrierID, PreparationID, DeviceID, SessionID, BootIdentity string
	Endpoint, ArtifactHash, TestArtifactHash                    string
	NativeSchemaHash, NativeSourceHash                          string
	ForwardPort                                                 int
}

type NetworkCaptureSourceCarrierReceipt struct {
	CarrierID    string
	AgentCreated bool
	Closed       bool
	Observation  *NetworkCaptureSourceCarrierObservation
}

type NetworkCaptureSourceCarrierProvider interface {
	WithNetworkCaptureSourceCarrier(context.Context, contracts.Device, contracts.PreparationRecord, NetworkCapturePlan,
		NetworkCaptureSourceCarrierAuthorization, func(NetworkCaptureSourceCarrierObservation) error,
		func(context.Context) error) (NetworkCaptureSourceCarrierReceipt, error)
}

// NetworkCaptureRoutingAdapter is independent so manual capture adapters need
// not discover routes. iOS source-identity is a pure shared-source read, while
// vpn-configuration admits the exact owner's separately journaled foreground
// observation; queryOnly never repeats that effect.
type NetworkCaptureRoutingAdapter interface {
	NetworkCaptureRouting(context.Context, contracts.Device, contracts.NativeNetworkCaptureRoutingRequest) (contracts.NativeNetworkCaptureRoutingResult, error)
}

// IOSConfigurationLeaseAdapter restores the Session-owned VPN configuration
// only after its capture runtimes have closed. Its request journal and receipt
// are independent of any capture Stop result or event watermark.
type IOSConfigurationLeaseAdapter interface {
	NetworkCaptureConfigurationRestore(context.Context, contracts.Device, contracts.NativeIOSConfigurationRestoreRequest) (contracts.NativeIOSConfigurationRestoreResult, error)
}

// SourceRetirementAuthorization is an internal, persisted closure intent. It
// authorizes one exact shared source, never an arbitrary bundle or process.
type SourceRetirementAuthorization struct {
	WorkspaceID          string
	SessionID            string
	CaptureID            string
	Generation           string
	PlanHash             string
	StopRequestID        string
	RequestID            string
	PreparationID        string
	ConnectionGeneration string
	SourceResourceID     string
	FenceProofRef        string
	OSRetirement         bool
	HoldID               string
	RunID                string
}

type sourceAuthorizationKey struct{}

// The preparation owner supplies this internal capability to its platform
// closer; it is never decoded from a native request or a device response.
func WithSourceRetirementAuthorization(ctx context.Context, authorization SourceRetirementAuthorization) context.Context {
	return context.WithValue(ctx, sourceAuthorizationKey{}, authorization)
}

func SourceRetirementAuthorizationFrom(ctx context.Context) (SourceRetirementAuthorization, bool) {
	value, ok := ctx.Value(sourceAuthorizationKey{}).(SourceRetirementAuthorization)
	return value, ok
}

// PreparationSourceLifecycle is composed by the Engine. Dependency IO happens
// outside the Authority device lane, before its transport/source is destroyed.
type PreparationSourceLifecycle interface {
	BeforeExecutorRetirement(context.Context, contracts.PreparationRecord, contracts.Device, ExecutorReplacementScope) error
	AfterExecutorRetirement(context.Context, contracts.PreparationRecord, contracts.Device, ExecutorReplacementScope, string) error
	// BeforePreparationClose closes the device-scoped network source. The bool
	// proves that the source can no longer affect the device; an error without
	// that proof must keep the preparation fenced.
	BeforePreparationClose(context.Context, contracts.PreparationRecord, contracts.Device, *SourceRetirementAuthorization) (bool, error)
	BeforePreparationSourceClose(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, SourceRetirementAuthorization) error
	AfterPreparationSourceClose(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, *SourceRetirementAuthorization) error
}

// SourceTerminationReceipt separates the formal stop acknowledgement, actual
// process exit and system observation. Unknown OS state is not disconnection.
type SourceTerminationReceipt struct {
	PreparationID       string                                `json:"preparationId"`
	SourceResourceID    string                                `json:"sourceResourceId"`
	DeviceID            string                                `json:"deviceId"`
	PlatformIdentityRef string                                `json:"platformIdentityRef"`
	BootIdentity        string                                `json:"bootIdentity"`
	BundleID            string                                `json:"bundleId"`
	StopOutput          string                                `json:"stopOutput"`
	ProcessInventory    string                                `json:"processInventory"`
	ProcessExited       bool                                  `json:"processExited"`
	PlatformState       string                                `json:"platformState"`
	PlatformOutput      string                                `json:"platformOutput"`
	ObservedAt          string                                `json:"observedAt"`
	Harmony             *HarmonyCaptureSourceFacts            `json:"harmony,omitempty"`
	Android             *AndroidCaptureSourceFacts            `json:"android,omitempty"`
	IOSPacketTunnel     *contracts.IOSPacketTunnelSourceFacts `json:"iosPacketTunnel,omitempty"`
}

// CaptureSourceDiagnosticError carries a private observation from a failed
// source operation. It preserves the original error and grants no closure proof.
type CaptureSourceDiagnosticError struct {
	Cause      error
	Diagnostic PreparationDiagnostic
}

func (e *CaptureSourceDiagnosticError) Error() string { return e.Cause.Error() }
func (e *CaptureSourceDiagnosticError) Unwrap() error { return e.Cause }

// Harmony OS retirement is independent of a native generation tombstone.
// BootIdentity in the outer receipt identifies the original source, not a fresh
// boot observation. A current cleanup controller must measure boot before fence.
type HarmonyCaptureSourceFacts struct {
	Basis       string          `json:"basis"`
	Proof       string          `json:"proof"`
	Intent      json.RawMessage `json:"intent"`
	Observation json.RawMessage `json:"observation"`
}

// Android source closure is an independent platform fact. It does not certify
// a native Stop, a final event watermark, or a graceful Go producer drain.
type AndroidCaptureSourceFacts struct {
	Basis string `json:"basis"`
	// Required for force_stopped: active_owned or inactive_owned_process.
	VPNStateAtStop string `json:"vpnStateAtStop"`
	// Scope is the original source's interface, never every TUN on the device.
	InterfaceRetirementBasis string            `json:"interfaceRetirementBasis"`
	UIDProcessesAbsent       bool              `json:"uidProcessesAbsent"`
	KernelTUNAbsent          bool              `json:"kernelTunAbsent"`
	NetworkSessionID         string            `json:"networkSessionId"`
	UserID                   string            `json:"userId"`
	UID                      string            `json:"uid"`
	PID                      string            `json:"pid"`
	ProcessStartTicks        string            `json:"processStartTicks"`
	ArtifactHash             string            `json:"artifactHash"`
	SignerSHA256             string            `json:"signerSha256"`
	VPNNetworkID             string            `json:"vpnNetworkId"`
	VPNInterface             string            `json:"vpnInterface"`
	StopAcknowledged         bool              `json:"stopAcknowledged"`
	VPNDisconnected          bool              `json:"vpnDisconnected"`
	NetworkAbsent            bool              `json:"networkAbsent"`
	InterfaceAbsent          bool              `json:"interfaceAbsent"`
	InventoryHashes          map[string]string `json:"inventoryHashes"`
}

type PreparationCaptureSourceCloser interface {
	TerminatePreparationCaptureSource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device, func() error) (SourceTerminationReceipt, error)
	ObservePreparationCaptureSource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device, SourceTerminationReceipt) (SourceTerminationReceipt, error)
}

type NetworkCaptureSourceAdapter interface {
	NetworkCaptureSourceFence(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureSourceFenceRequest, func() error) (contracts.NativeNetworkCaptureSourceFenceResult, error)
	NetworkCaptureSourceRetirement(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureSourceRetirementRequest, func() error) (contracts.NativeNetworkCaptureResult, error)
}

// IOSPacketSourceAdapter separates the persistent PacketTunnel owner from a
// replaceable Runner. Observation never dispatches the original capture Stop.
type IOSPacketSourceAdapter interface {
	IOSPacketSourceFence(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeIOSPacketSourceFenceRequest, func() error) (contracts.NativeIOSPacketSourceFenceResult, error)
	IOSPacketSourceObserve(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeIOSPacketSourceObserveRequest) (contracts.NativeIOSPacketSourceObserveResult, error)
	IOSPacketSourceEvents(context.Context, contracts.Device, contracts.NativeIOSPacketSourceEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error)
	IOSPacketSourceRetirement(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeIOSPacketSourceRetirementRequest, func() error) (contracts.NativeNetworkCaptureResult, error)
}
