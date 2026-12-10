package providers

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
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
	ExecuteApp(context.Context, contracts.Device, AppRequest, AppCommands) error
}

// AppCommands is the admitted execution source's durable command boundary.
// A provider must use it for every mutating tool invocation. Read-only identity
// checks remain ordinary platform reads; they cannot authorize a second effect.
type AppCommands interface {
	Run(context.Context, Command) ([]byte, error)
	RunFile(context.Context, Command, string) ([]byte, error)
}

// AppFreshness is the optional owning-layer contract a platform provider
// implements when it can align the installed copy of an App with the exact
// artifact a run resolved. Unlike ExecuteApp("install"), which always
// transfers, EnsureAppFresh compares a deterministic build fingerprint of the
// artifact against the fingerprint installed on the device and skips the
// transfer only when both agree. A downgrade is still a reinstall: the run's
// contract is that the device executes this exact artifact, never the newest
// one the device happens to carry. Freshening never clears application data;
// only the reinstall reset owns that semantic.
type AppFreshness interface {
	EnsureAppFresh(ctx context.Context, d contracts.Device, appID, artifact string, commands AppCommands) error
}

// AppTerminalError is reserved for an actual complete platform terminal failure.
// A non-zero host exit, timeout, or missing callback is not this proof.
type AppTerminalError struct {
	Code           string
	Stdout, Stderr []byte // Exact command streams interpreted as the terminal failure.
}

func (e *AppTerminalError) Error() string { return e.Code }

type AppRequest struct {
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
