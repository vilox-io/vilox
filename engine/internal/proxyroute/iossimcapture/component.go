// Package iossimcapture owns the explicitly configured, signed macOS per-app
// proxy component. It never substitutes launch environment proxy variables or
// changes shared Mac proxy preferences.
package iossimcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

//go:embed Sources/*.swift build.py
var sources embed.FS

const ProviderID = "dev.vilox.simulatorcapture.provider"

// Capture is hosted only by the product application, independent of its UI.
const ManagedApplication = "/Applications/Vilox Studio.app"
const HostID = "dev.vilox.studio"
const HostMode = "--capture-component"
const HostReceipt = "Contents/Resources/ios-simulator-capture.json"
const SetupRequired = "IOS_SIMULATOR_CAPTURE_COMPONENT_SETUP_REQUIRED"

var ErrConfigurationPresent = errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_ABSENCE_UNCONFIRMED")

type Target struct {
	Kind        string   `json:"kind"`
	SimulatorID string   `json:"simulatorID,omitempty"`
	AppIDs      []string `json:"appIDs,omitempty"`
}
type Configuration struct {
	IngressToken      string   `json:"ingressToken,omitempty"`
	SessionID         string   `json:"sessionID"`
	CaptureID         string   `json:"captureID"`
	Generation        string   `json:"generation"`
	ProxyHost         string   `json:"proxyHost"`
	ProxyPort         uint16   `json:"proxyPort"`
	Targets           []Target `json:"targets"`
	LoopbackEndpoints []string `json:"loopbackEndpoints"`
}

// LoopbackEndpoint normalizes the destination spelling used by both the
// session's owned routes and the provider's original flow receipts.
func LoopbackEndpoint(endpoint string) string {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return ""
	}
	if address, err := netip.ParseAddr(host); err == nil && address.Unmap().IsLoopback() {
		return net.JoinHostPort(address.Unmap().String(), port)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return net.JoinHostPort(host, port)
	}
	return ""
}

func (c Configuration) AllowsEndpoint(endpoint string) bool {
	loopback := LoopbackEndpoint(endpoint)
	return loopback == "" || slices.Contains(c.LoopbackEndpoints, loopback)
}

type RegistryIdentity struct {
	RegistryID       string `json:"registryID"`
	RegistryEpoch    string `json:"registryEpoch"`
	ProviderEpoch    string `json:"providerEpoch"`
	RegistryRevision uint64 `json:"registryRevision"`
}
type RegistryRequest struct {
	Action            string               `json:"action"`
	OperationID       string               `json:"operationID"`
	Registry          RegistryIdentity     `json:"registry"`
	Configuration     *Configuration       `json:"configuration,omitempty"`
	SessionID         string               `json:"sessionID"`
	CaptureID         string               `json:"captureID"`
	Generation        string               `json:"generation"`
	ConfigurationHash string               `json:"configurationHash"`
	After             uint64               `json:"after"`
	HighWatermark     uint64               `json:"highWatermark"`
	JournalID         string               `json:"journalID"`
	Bootstrap         bool                 `json:"bootstrap"`
	Checkpoint        *CheckpointRequest   `json:"checkpoint,omitempty"`
	LossRetirement    *StoppedLossTerminal `json:"lossRetirement,omitempty"`
}

// ConfigurationIdentity agrees with Swift's sorted-key, unescaped JSON. The
// secret contributes to identity but is never included in public readback.
func ConfigurationIdentity(configuration Configuration) string {
	data, _ := json.Marshal(configuration)
	var value any
	_ = json.Unmarshal(data, &value)
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	hash := sha256.Sum256(bytes.TrimSuffix(canonical.Bytes(), []byte("\n")))
	return hex.EncodeToString(hash[:])
}

func (r RegistryRequest) validate() error {
	if r.Registry.RegistryID == "" || r.Registry.RegistryEpoch == "" {
		return errors.New("HOST_CAPTURE_REGISTRY_IDENTITY_REQUIRED")
	}
	switch r.Action {
	case "add", "drain", "stop", "remove", "shutdown", "status", "operation-status", "checkpoint-begin", "checkpoint-status", "checkpoint-release", "checkpoint-cancel":
	default:
		return errors.New("HOST_CAPTURE_REGISTRY_ACTION_INVALID")
	}
	if r.Action != "status" && r.Action != "checkpoint-status" && r.OperationID == "" {
		return errors.New("HOST_CAPTURE_REGISTRY_OPERATION_REQUIRED")
	}
	if r.Action == "add" {
		if r.Configuration == nil || r.Configuration.LoopbackEndpoints == nil || ConfigurationIdentity(*r.Configuration) != r.ConfigurationHash || r.Configuration.SessionID != r.SessionID || r.Configuration.CaptureID != r.CaptureID || r.Configuration.Generation != r.Generation {
			return errors.New("HOST_CAPTURE_REGISTRY_ENTRY_CHANGED")
		}
	} else if r.Configuration != nil {
		return errors.New("HOST_CAPTURE_REGISTRY_CONFIGURATION_NOT_ALLOWED")
	}
	if r.Bootstrap && (r.Action != "add" || r.Registry.ProviderEpoch != "" || r.Registry.RegistryRevision != 0) {
		return errors.New("HOST_CAPTURE_REGISTRY_BOOTSTRAP_INVALID")
	}
	if r.LossRetirement != nil && r.Action != "remove" {
		return errors.New("HOST_CAPTURE_LOSS_RETIREMENT_NOT_ALLOWED")
	}
	if err := r.validateCheckpoint(); err != nil {
		return err
	}
	return nil
}

type Event struct {
	Sequence       uint64 `json:"sequence"`
	Data           map[string]any
	wireData       json.RawMessage
	parsedSequence uint64
}

// Data is the complete native event object. Retain that wire object when a
// Status is persisted; wrapping it in Data again would change it on every read.
func (e Event) MarshalJSON() ([]byte, error) {
	if len(e.wireData) == 0 {
		return nil, errors.New("HOST_CAPTURE_EVENT_WIRE_REQUIRED")
	}
	if e.Sequence != e.parsedSequence {
		return nil, errors.New("HOST_CAPTURE_EVENT_SEQUENCE_CHANGED")
	}
	return e.wireData, nil
}

func (e *Event) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil {
		return err
	}
	var header struct {
		Sequence uint64 `json:"sequence"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return err
	}
	*e = Event{Sequence: header.Sequence, Data: data, wireData: append(json.RawMessage(nil), raw...), parsedSequence: header.Sequence}
	return nil
}

// JournalFailure is the producer's first sticky failure, before its fail-stop.
// Frontiers are actual append/delivery/ACK observations, never repaired values.
type JournalFailure struct {
	Contract         string `json:"contract"`
	Operation        string `json:"operation"`
	ErrorDomain      string `json:"errorDomain"`
	ErrorCode        int64  `json:"errorCode"`
	ObservedSequence uint64 `json:"observedSequence"`
	AppendedThrough  uint64 `json:"appendedThrough"`
	CommittedAfter   uint64 `json:"committedAfter"`
	DeliveredThrough uint64 `json:"deliveredThrough"`
}
type StoppedLossTerminal struct {
	Contract            string           `json:"contract"`
	StopOperationID     string           `json:"stopOperationID"`
	Registry            RegistryIdentity `json:"registry"`
	SessionID           string           `json:"sessionID"`
	CaptureID           string           `json:"captureID"`
	Generation          string           `json:"generation"`
	ConfigurationHash   string           `json:"configurationHash"`
	BuildIdentity       string           `json:"buildIdentity"`
	JournalID           string           `json:"journalID"`
	Failure             JournalFailure   `json:"failure"`
	Sequence            uint64           `json:"sequence"`
	AppendedThrough     uint64           `json:"appendedThrough"`
	CommittedAfter      uint64           `json:"committedAfter"`
	DeliveredThrough    uint64           `json:"deliveredThrough"`
	Drained             bool             `json:"drained"`
	CallbacksJoined     bool             `json:"callbacksJoined"`
	ActiveFlows         int              `json:"activeFlows"`
	AdmissionFenced     bool             `json:"admissionFenced"`
	JournalWriterClosed bool             `json:"journalWriterClosed"`
	JournalRetained     bool             `json:"journalRetained"`
}

// The new contract requires every zero-valued frontier/count to be present.
// Old source statuses do not gain retirement authority from omitted fields.
func decodeLossFields(raw []byte, value any, required ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for _, key := range required {
		if len(fields[key]) == 0 || bytes.Equal(bytes.TrimSpace(fields[key]), []byte("null")) {
			return errors.New("HOST_CAPTURE_LOSS_FIELD_REQUIRED:" + key)
		}
	}
	return json.Unmarshal(raw, value)
}
func (f *JournalFailure) UnmarshalJSON(raw []byte) error {
	type plain JournalFailure
	return decodeLossFields(raw, (*plain)(f), "contract", "operation", "errorDomain", "errorCode", "observedSequence", "appendedThrough", "committedAfter", "deliveredThrough")
}
func (t *StoppedLossTerminal) UnmarshalJSON(raw []byte) error {
	type plain StoppedLossTerminal
	return decodeLossFields(raw, (*plain)(t), "contract", "stopOperationID", "registry", "sessionID", "captureID", "generation", "configurationHash", "buildIdentity", "journalID", "failure", "sequence", "appendedThrough", "committedAfter", "deliveredThrough", "drained", "callbacksJoined", "activeFlows", "admissionFenced", "journalWriterClosed", "journalRetained")
}
func (f JournalFailure) Valid() bool {
	return f.Contract == "mac_app_proxy_journal_failure_v1" && (f.Operation == "append" || f.Operation == "page") && f.ErrorDomain != "" && f.CommittedAfter <= f.DeliveredThrough && f.DeliveredThrough <= f.AppendedThrough && f.AppendedThrough <= f.ObservedSequence
}
func (t StoppedLossTerminal) Valid() bool {
	return t.Contract == "mac_app_proxy_stopped_loss_v1" && t.StopOperationID != "" && t.Registry.RegistryID != "" && t.Registry.RegistryEpoch != "" && t.Registry.ProviderEpoch != "" && t.SessionID != "" && t.CaptureID != "" && t.Generation != "" && t.ConfigurationHash != "" && t.BuildIdentity != "" && t.JournalID != "" && t.Failure.Valid() && t.Sequence == t.Failure.ObservedSequence && t.AppendedThrough == t.Failure.AppendedThrough && t.CommittedAfter == t.Failure.CommittedAfter && t.DeliveredThrough == t.Failure.DeliveredThrough && t.Drained && t.CallbacksJoined && t.ActiveFlows == 0 && t.AdmissionFenced && t.JournalWriterClosed && t.JournalRetained
}

type ProviderStatus struct {
	JournalFailure    *JournalFailure  `json:"journalFailure,omitempty"`
	Registry          RegistryIdentity `json:"registry"`
	ConfigurationHash string           `json:"configurationHash"`
	EntryState        string           `json:"entryState"`
	CallbacksJoined   bool             `json:"callbacksJoined"`
	BuildIdentity     string           `json:"buildIdentity"`
	SessionID         string           `json:"sessionID"`
	CaptureID         string           `json:"captureID"`
	Generation        string           `json:"generation"`
	JournalID         string           `json:"journalID"`
	ActiveFlows       int              `json:"activeFlows"`
	Sequence          uint64           `json:"sequence"`
	After             uint64           `json:"after"`
	HighWatermark     uint64           `json:"highWatermark"`
	Through           uint64           `json:"through"`
	CommittedAfter    uint64           `json:"committedAfter"`
	More              bool             `json:"more"`
	Draining          bool             `json:"draining"`
	Drained           bool             `json:"drained"`
	EventsLost        bool             `json:"eventsLost"`
	JournalError      string           `json:"journalError"`
	Events            []Event          `json:"events"`
}

type Status struct {
	StoppedLossTerminal         *StoppedLossTerminal `json:"stoppedLossTerminal,omitempty"`
	Registry                    RegistryIdentity     `json:"registry"`
	EntryPresent                bool                 `json:"entryPresent"`
	EntryState                  string               `json:"entryState"`
	ConfigurationHash           string               `json:"configurationHash"`
	OperationID                 string               `json:"operationID"`
	OperationAction             string               `json:"operationAction"`
	OperationState              string               `json:"operationState"`
	Removed                     bool                 `json:"removed"`
	EntryTerminal               *ProviderStatus      `json:"entryTerminal"`
	EntryCount                  int                  `json:"entryCount"`
	ErrorCode                   string               `json:"errorCode"`
	configurationObserved       bool
	configurationStateObserved  bool
	BuildIdentity               string            `json:"buildIdentity"`
	InstalledConfiguration      bool              `json:"installedConfiguration"`
	Enabled                     bool              `json:"enabled"`
	Status                      int               `json:"status"`
	RoutingMethod               string            `json:"routingMethod"`
	SourceScopeVerified         bool              `json:"sourceScopeVerified"`
	ConfigurationState          string            `json:"configurationState,omitempty"`
	ManagementConfigurationHash string            `json:"managementConfigurationHash,omitempty"`
	RetiredRegistry             *RetiredRegistry  `json:"retiredRegistry,omitempty"`
	Configuration               Configuration     `json:"configuration"`
	Provider                    *ProviderStatus   `json:"provider"`
	Checkpoint                  *CheckpointStatus `json:"checkpoint,omitempty"`
	Properties                  []struct {
		BundleID         string `json:"bundleID"`
		Enabled          bool   `json:"enabled"`
		AwaitingApproval bool   `json:"awaitingUserApproval"`
	} `json:"properties"`
	Result    string `json:"result"`
	Completed bool   `json:"completed"`
}

type RegistryConfiguration struct {
	RegistryID        string `json:"registryID"`
	RegistryEpoch     string `json:"registryEpoch"`
	HostBoot          string `json:"hostBoot"`
	ComponentIdentity string `json:"componentIdentity"`
}
type RetiredRegistry struct {
	Configuration RegistryConfiguration `json:"configuration"`
	Registry      RegistryIdentity      `json:"registry"`
	OperationID   string                `json:"operationID"`
}

func (s *Status) UnmarshalJSON(data []byte) error {
	type wire Status
	var value wire
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var presence struct {
		InstalledConfiguration *bool `json:"installedConfiguration"`
		Enabled                *bool `json:"enabled"`
		Status                 *int  `json:"status"`
	}
	if err := json.Unmarshal(data, &presence); err != nil {
		return err
	}
	*s = Status(value)
	s.configurationObserved = presence.InstalledConfiguration != nil
	s.configurationStateObserved = presence.Enabled != nil && presence.Status != nil
	return nil
}

// A retained manager is inert only after the controller's original zero-entry
// shutdown, disconnect, save and exact typed readback. It is not a drain proof.
func (s Status) ConfigurationInactive(buildIdentity string) bool {
	if !s.configurationObserved || s.BuildIdentity != buildIdentity || s.Provider != nil {
		return false
	}
	if !s.InstalledConfiguration {
		return true
	}
	retired := s.RetiredRegistry
	return s.configurationStateObserved && !s.Enabled && (s.Status == 0 || s.Status == 1) && s.ConfigurationState == "inactive" &&
		s.SourceScopeVerified && s.RoutingMethod == "transparent" && len(s.ManagementConfigurationHash) == 64 && retired != nil &&
		retired.OperationID != "" && retired.Registry.RegistryID != "" && retired.Registry.RegistryEpoch != "" && retired.Registry.ProviderEpoch != "" &&
		retired.Configuration.RegistryID == retired.Registry.RegistryID && retired.Configuration.RegistryEpoch == retired.Registry.RegistryEpoch &&
		retired.Configuration.HostBoot != "" && len(retired.Configuration.ComponentIdentity) == 64
}

// Unlike ObserveConfigurationAbsent, this accepts an installation-owned inert
// manager. Callers still prove original writers, Provider exit and bridge join.
func (c Component) ObserveConfigurationInactive(ctx context.Context) (Status, error) {
	status, err := c.Run(ctx, nil, "status")
	if err != nil {
		return status, err
	}
	if status.ConfigurationInactive(c.Identity) {
		return status, nil
	}
	if status.InstalledConfiguration && status.ConfigurationState == "active" {
		return status, ErrConfigurationPresent
	}
	return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_ABSENCE_UNCONFIRMED")
}

// This is a global preferences observation by the current signed component,
// independent of an earlier component's capture or operation outcome.
func (c Component) ObserveConfigurationAbsent(ctx context.Context) (Status, error) {
	status, err := c.Run(ctx, nil, "status")
	if err != nil {
		return status, err
	}
	if status.BuildIdentity != c.Identity || !status.configurationObserved {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_ABSENCE_UNCONFIRMED")
	}
	if status.InstalledConfiguration {
		return status, ErrConfigurationPresent
	}
	if status.Provider != nil {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_ABSENCE_UNCONFIRMED")
	}
	return status, nil
}

type Component struct {
	App        string
	Executable string
	Identity   string
}

func SourceIdentity() string {
	entries, _ := sources.ReadDir("Sources")
	names := []string{"build.py"}
	for _, e := range entries {
		names = append(names, "Sources/"+e.Name())
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		data, _ := sources.ReadFile(name)
		hash := sha256.Sum256(data)
		fmt.Fprintf(&b, "%s:%x\n", name, hash)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Resolve validates the exact signed source artifact before dispatch. Profile
// installation and platform approval remain independent of compilation.
func Resolve(ctx context.Context) (Component, error) {
	app := os.Getenv("VILOX_IOS_SIMULATOR_CAPTURE_APP")
	if app == "" {
		app = ManagedApplication
	}
	if !filepath.IsAbs(app) {
		return Component{}, errors.New(SetupRequired)
	}
	app = filepath.Clean(app)
	data, err := os.ReadFile(filepath.Join(app, HostReceipt))
	if err != nil {
		return Component{}, fmt.Errorf("%s: %w", SetupRequired, err)
	}
	var manifest struct {
		BuildIdentity string `json:"buildIdentity"`
		Signed        bool   `json:"hostSignedWithProvisioningProfile"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return Component{}, err
	}
	if !manifest.Signed {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_SIGNING_REQUIRED")
	}
	if manifest.BuildIdentity != SourceIdentity() {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run(); err != nil {
		return Component{}, fmt.Errorf("%s: signature verification: %w", SetupRequired, err)
	}
	for _, path := range []string{filepath.Join(app, "Contents/embedded.provisionprofile"), filepath.Join(app, "Contents/Library/SystemExtensions", ProviderID+".systemextension/Contents/embedded.provisionprofile")} {
		if _, err = os.Stat(path); err != nil {
			return Component{}, fmt.Errorf("%s: profile required: %w", SetupRequired, err)
		}
	}
	raw, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Contents/Info.plist")).Output()
	if err != nil || strings.TrimSpace(string(raw)) != HostID {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_HOST_IDENTITY_INVALID")
	}
	raw, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", filepath.Join(app, "Contents/Info.plist")).Output()
	executable := strings.TrimSpace(string(raw))
	if err != nil || executable == "" || filepath.Base(executable) != executable {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_HOST_IDENTITY_INVALID")
	}
	return Component{App: app, Executable: filepath.Join(app, "Contents/MacOS", executable), Identity: manifest.BuildIdentity}, nil
}

// Run is one canonical invocation. Effectful callers persist their intent first;
// timeout/cancellation cannot be interpreted as no side effect or permission to
// replay the operation. The caller reconciles through read-only status.
func (c Component) Run(ctx context.Context, input *Configuration, args ...string) (Status, error) {
	if input != nil || len(args) != 1 {
		return Status{}, errors.New("HOST_CAPTURE_REGISTRY_OPERATION_REQUIRED")
	}
	switch args[0] {
	case "status", "activation-status", "activate", "deactivate":
	default:
		return Status{}, errors.New("HOST_CAPTURE_REGISTRY_OPERATION_REQUIRED")
	}
	return c.runCommand(ctx, nil, args...)
}

// RegistryReadTiming observes the original read without retaining its input or
// output. Controller execution includes startup, preferences, IPC and output;
// validation includes the complete codesign verification.
type RegistryReadTiming struct {
	RequestMarshalNs  int64 `json:"requestMarshalNs"`
	ProviderIPCWaitNs int64 `json:"providerIPCWaitNs"`
	ValidationNs      int64 `json:"validationNs"`
	ValidationCount   int   `json:"validationCount"`
	ControllerExecNs  int64 `json:"controllerExecNs"`
	DecodeValidateNs  int64 `json:"decodeValidateNs"`
}

type registryReadTimingKey struct{}

// WithRegistryReadTiming attaches caller-owned timing storage to one synchronous
// read. It is not part of the registry request, persisted status or proof.
func WithRegistryReadTiming(ctx context.Context, timing *RegistryReadTiming) context.Context {
	return context.WithValue(ctx, registryReadTimingKey{}, timing)
}

// A reader belongs to one finite collector and one copied component/scope. It
// cannot configure the provider or select a new artifact between page reads.
type registryReader struct {
	component Component
	scope     RegistryRequest
}

// NewRegistryReader verifies the complete signed component once for a finite
// journal collection. Product installation requires idle mapped executables and
// exact source close for capture payload changes; this is not a global cache.
func (c Component) NewRegistryReader(ctx context.Context, scope RegistryRequest) (*registryReader, error) {
	if err := scope.validate(); err != nil {
		return nil, err
	}
	if scope.Action != "status" {
		return nil, errors.New("HOST_CAPTURE_REGISTRY_PAGE_READ_REQUIRED")
	}
	if err := acquireRegistryReadIPC(ctx); err != nil {
		return nil, err
	}
	defer releaseProviderIPC()
	if err := c.validateCommand(ctx); err != nil {
		return nil, err
	}
	scope.After, scope.HighWatermark, scope.JournalID = 0, 0, ""
	return &registryReader{component: c, scope: scope}, nil
}

func (r *registryReader) Read(ctx context.Context, request RegistryRequest) (Status, error) {
	scope := request
	// Cursor continuity and journal identity still belong to the original page
	// validation. The signed component, entry owner and selected scope stay fixed.
	scope.After, scope.HighWatermark, scope.JournalID = 0, 0, ""
	if scope != r.scope {
		return Status{}, errors.New("HOST_CAPTURE_REGISTRY_READER_SCOPE_CHANGED")
	}
	return r.component.runRegistry(ctx, request, r.component.runValidatedCommand)
}

// RunRegistry reads only the exact entry/original operation. All source mutations
// use the supervised RegistryOperation child and its pre-dispatch admission.
func (c Component) RunRegistry(ctx context.Context, request RegistryRequest) (Status, error) {
	return c.runRegistry(ctx, request, c.runCommand)
}

func (c Component) runRegistry(ctx context.Context, request RegistryRequest, run func(context.Context, []byte, ...string) (Status, error)) (Status, error) {
	if err := request.validate(); err != nil {
		return Status{}, err
	}
	if request.Action != "status" && request.Action != "operation-status" && request.Action != "checkpoint-status" {
		return Status{}, errors.New("HOST_CAPTURE_REGISTRY_READ_ONLY_ACTION_REQUIRED")
	}
	timing, _ := ctx.Value(registryReadTimingKey{}).(*RegistryReadTiming)
	started := time.Now()
	data, err := json.Marshal(request)
	if timing != nil {
		timing.RequestMarshalNs = time.Since(started).Nanoseconds()
	}
	if err != nil {
		return Status{}, err
	}
	if err = acquireRegistryReadIPC(ctx); err != nil {
		return Status{}, err
	}
	defer releaseProviderIPC()
	status, err := run(ctx, data, "registry-read")
	if err == nil && request.Action == "checkpoint-status" && (status.Checkpoint == nil || status.Checkpoint.CheckpointID != request.Checkpoint.CheckpointID || status.ConfigurationHash != request.ConfigurationHash || status.Configuration.SessionID != request.SessionID || status.Configuration.CaptureID != request.CaptureID || status.Configuration.Generation != request.Generation || status.Registry.RegistryID != request.Registry.RegistryID || status.Registry.RegistryEpoch != request.Registry.RegistryEpoch || status.Registry.ProviderEpoch != request.Registry.ProviderEpoch) {
		return status, errors.New("HOST_CAPTURE_CHECKPOINT_READBACK_UNCONFIRMED")
	}
	return status, err
}

func acquireRegistryReadIPC(ctx context.Context) error {
	started := time.Now()
	err := acquireProviderIPC(ctx)
	if timing, _ := ctx.Value(registryReadTimingKey{}).(*RegistryReadTiming); timing != nil {
		timing.ProviderIPCWaitNs = time.Since(started).Nanoseconds()
	}
	return err
}

func (c Component) validateCommand(ctx context.Context) error {
	timing, _ := ctx.Value(registryReadTimingKey{}).(*RegistryReadTiming)
	started := time.Now()
	validationErr := c.validate(ctx)
	if timing != nil {
		timing.ValidationNs = time.Since(started).Nanoseconds()
		timing.ValidationCount++
	}
	return validationErr
}

func (c Component) runCommand(ctx context.Context, input []byte, args ...string) (Status, error) {
	if err := c.validateCommand(ctx); err != nil {
		return Status{}, err
	}
	return c.runValidatedCommand(ctx, input, args...)
}

func (c Component) runValidatedCommand(ctx context.Context, input []byte, args ...string) (Status, error) {
	timing, _ := ctx.Value(registryReadTimingKey{}).(*RegistryReadTiming)
	timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	command := exec.CommandContext(timeout, c.Executable, append([]string{HostMode}, args...)...)
	if input != nil {
		command.Stdin = bytes.NewReader(input)
	}
	started := time.Now()
	data, err := command.Output()
	if timing != nil {
		timing.ControllerExecNs = time.Since(started).Nanoseconds()
	}
	started = time.Now()
	if timing != nil {
		defer func() { timing.DecodeValidateNs = time.Since(started).Nanoseconds() }()
	}
	var status Status
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) > 0 {
		if decodeErr := json.Unmarshal(lines[len(lines)-1], &status); decodeErr != nil {
			return status, errors.Join(err, decodeErr)
		}
	}
	if status.ErrorCode != "" {
		return status, errors.New(status.ErrorCode)
	}
	if status.Result == "system_approval_required" {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_SYSTEM_APPROVAL_REQUIRED")
	}
	if err != nil {
		return status, fmt.Errorf("IOS_SIMULATOR_CAPTURE_COMPONENT_OPERATION_UNCONFIRMED: %w", err)
	}
	if status.Provider != nil && status.Provider.BuildIdentity != c.Identity {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if status.BuildIdentity != "" && status.BuildIdentity != c.Identity {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if status.InstalledConfiguration && (!status.SourceScopeVerified || status.RoutingMethod != "transparent") {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_SCOPE_UNCONFIRMED")
	}
	return status, nil
}

func (c Component) validate(ctx context.Context) error {
	manifestData, validateErr := os.ReadFile(filepath.Join(c.App, HostReceipt))
	if validateErr != nil {
		return validateErr
	}
	var manifest struct {
		Identity string `json:"buildIdentity"`
		Signed   bool   `json:"hostSignedWithProvisioningProfile"`
	}
	if validateErr = json.Unmarshal(manifestData, &manifest); validateErr != nil {
		return validateErr
	}
	if !manifest.Signed || manifest.Identity != c.Identity {
		return errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if validateErr = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", c.App).Run(); validateErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(ctxErr, validateErr)
		}
		return validateErr
	}
	return nil
}
