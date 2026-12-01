package providers

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// AppManager uses official platform management tools. It does not need a
// native UI executor, observations, test definitions, or a test worker.
type AppManager interface {
	Apps(context.Context, contracts.Device) (contracts.AppInventory, error)
	// Parse identity only. ExecuteApp retains frozen-path and bundle-identity
	// admission; the platform installer owns signature, ABI and platform
	// admission.
	AppArtifactIdentity(context.Context, contracts.Device, string) (string, error)
	// ExecuteApp receives the admitted source's immutable absolute deadline.
	// Platform transfers must not renew it or impose an earlier receipt cutoff.
	ExecuteApp(context.Context, contracts.Device, AppRequest, AppCommands) (string, error)
}

// PreparedAppLifecycle declares a platform's native management lifecycle.
// It must preserve launch/activation semantics and prove the existing local
// Registry binding. It cannot dispatch a mutation or create a replacement.
type PreparedAppLifecycle interface {
	PreparedAppLifecycle(contracts.Device, string) (string, error)
}

// AppInspector reads the selected installed App's authoritative platform
// metadata. Component declarations are not a launch or execution permission.
type AppInspector interface {
	InspectApp(context.Context, contracts.Device, string) (contracts.AppInspection, error)
}

// InspectionFromInventory retains platform inventory identity/completeness and
// requires an exact selected App. It does not invent missing platform fields.
func InspectionFromInventory(d contracts.Device, appID string, inventory contracts.AppInventory) (contracts.AppInspection, error) {
	if inventory.DeviceID != d.DeviceID || !inventory.Complete {
		return contracts.AppInspection{}, errors.New("APP_INSPECTION_INVENTORY_UNCONFIRMED")
	}
	var found *contracts.InstalledApp
	for index := range inventory.Apps {
		if inventory.Apps[index].AppID == appID {
			if found != nil {
				return contracts.AppInspection{}, errors.New("APP_INSPECTION_APP_AMBIGUOUS")
			}
			found = &inventory.Apps[index]
		}
	}
	if found == nil {
		return contracts.AppInspection{}, errors.New("APP_NOT_INSTALLED")
	}
	return contracts.AppInspection{DeviceID: d.DeviceID, Platform: d.Platform, App: *found, Source: inventory.Source, ObservedAt: inventory.ObservedAt}, nil
}

// AppCommands is the admitted execution source's durable command boundary.
// A provider must use it for every mutating tool invocation. Read-only identity
// checks remain ordinary platform reads; they cannot authorize a second effect.
type AppCommands interface {
	Run(context.Context, Command) ([]byte, error)
	RunFile(context.Context, Command, string) ([]byte, error)
	Transaction(string, map[string]string) error
}

type AppTransactionManager interface {
	InspectAppTransaction(context.Context, contracts.Device, AppRequest, map[string]string) (string, error)
	RetireAppTransaction(context.Context, contracts.Device, AppRequest, map[string]string, AppCommands) (string, error)
}

// AppFailureInterpreter recognizes a complete platform refusal from the
// original recorded command. The caller proves source ownership and command
// closure; implementations must not query the device or dispatch another effect.
type AppFailureInterpreter interface {
	InterpretAppFailure(contracts.Device, AppRequest, Command, []byte, []byte) (*AppTerminalError, error)
}

// AppTerminalError is reserved for an actual complete platform terminal failure.
// A non-zero host exit, timeout, or missing callback is not this proof.
type AppTerminalError struct {
	Code, Proof    string
	Stdout, Stderr []byte // Exact command streams interpreted as the terminal failure.
}

func (e *AppTerminalError) Error() string { return e.Code }

type AppRequest struct {
	IOSAgentControl                               *IOSAgentControlTool `json:"iosAgentControl,omitempty"`
	Action, AppID, Artifact, Ability, Module, URL string
}

// AppRejected means no mutating tool was invoked. Once dispatch starts, an
// absent/invalid receipt stays unknown; a tool timeout is never a rejection.
type AppRejected struct{ Cause error }

func (e *AppRejected) Error() string { return e.Cause.Error() }
func (e *AppRejected) Unwrap() error { return e.Cause }
func RejectApp(err error) error      { return &AppRejected{Cause: err} }

var appIDPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)+$`)

func ValidAppID(id string) bool { return len(id) <= 255 && appIDPattern.MatchString(id) }

func ValidateAppRequest(r AppRequest) error {
	if !ValidAppID(r.AppID) {
		return errors.New("APP_ID_INVALID")
	}
	switch r.Action {
	case "ios-agent-control":
		if r.IOSAgentControl == nil {
			return errors.New("IOS_AGENT_CONTROL_TOOL_REQUIRED")
		}
		return nil
	case "install", "uninstall", "launch", "terminate":
		return nil
	case "open-url":
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme == "" || u.User != nil || strings.ContainsAny(r.URL, "\x00\r\n") {
			return errors.New("APP_URL_INVALID")
		}
		return nil
	default:
		return errors.New("APP_ACTION_UNSUPPORTED")
	}
}

// AppInstallationCheckpoint is owned by the existing management source. The
// platform validates Binding; it is not an Android transaction or a NativeInput.
type AppInstallationCheckpoint struct {
	Evidence map[string][]byte `json:"evidence,omitempty"`
	// TerminalReceipt is the original terminal frame verified by the platform
	// adapter. A device worker's done file is one producer, not the contract:
	// an owned host command can finish before its device publication succeeds.
	TerminalReceipt []byte `json:"terminalReceipt,omitempty"`
	Kind            string `json:"kind"`
	SourceID        string `json:"sourceId"`
	OperationID     string `json:"operationId"`
	RequestHash     string `json:"requestHash"`
	Deadline        string `json:"deadline"`
	Binding         []byte `json:"binding"`
	Outcome         string `json:"outcome,omitempty"`
	Proof           string `json:"proof,omitempty"`
	ErrorCode       string `json:"errorCode,omitempty"`
	ProducerClosed  bool   `json:"producerClosed"`
	MaterialClosed  bool   `json:"materialClosed"`
}

// Terminal evidence ends the platform producer. Local artifact cleanup is a
// separate fact; a retired-before-effect source need not invent an old done.
func (c AppInstallationCheckpoint) HasTerminalEvidence() bool {
	if !c.ProducerClosed || c.Proof == "" {
		return false
	}
	if c.Outcome == "retired_before_effect" && len(c.Evidence["claim/retired"]) > 0 && len(c.Evidence["producer.closed"]) > 0 {
		return true
	}
	if c.Outcome == "retired_before_effect" && len(c.Evidence["job"]) > 0 && len(c.Evidence["prepared"]) > 0 &&
		len(c.Evidence["claim/owner"]) > 0 && len(c.Evidence["claim/decision"]) > 0 && len(c.Evidence["producer.closed"]) > 0 {
		return true
	}
	if len(c.Evidence["job"]) == 0 || len(c.Evidence["ready"]) == 0 {
		return false
	}
	switch c.Outcome {
	case "settled_ok", "settled_error":
		return len(c.TerminalReceipt) > 0
	case "retired_before_effect":
		return len(c.Evidence["done"]) > 0 || len(c.Evidence["producer.closed"]) > 0
	default:
		return false
	}
}

type AppInstallationOwner struct{ SourceID, OperationID, WorkspaceID, RequestHash, Deadline string }
type AppInstallationRecorder interface {
	InstallationOwner() AppInstallationOwner
	CheckpointInstallation(AppInstallationCheckpoint) error
}
type AppInstallationRecovery interface {
	InspectAppInstallation(context.Context, contracts.Device, AppRequest, AppInstallationCheckpoint) (AppInstallationCheckpoint, error)
	RetireAppInstallation(context.Context, contracts.Device, AppRequest, AppInstallationCheckpoint, AppCommands) (AppInstallationCheckpoint, error)
}
