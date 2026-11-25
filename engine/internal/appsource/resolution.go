package appsource

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// FailureResolution interprets a complete original platform receipt after its
// source has exited. It supplements the immutable journal's unknown result;
// it never dispatches a command or changes the recorded outcome.
type FailureResolution struct {
	Binding Binding       `json:"binding"`
	Command CommandResult `json:"command"`
	Result  Result        `json:"result"`
}

var failureCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)
var androidIdentityNumber = regexp.MustCompile(`^[0-9]+$`)

// OriginalFailureCommand admits a closed command for platform-specific receipt
// interpretation. It never interprets the output or promotes an exit code.
func OriginalFailureCommand(s Snapshot) (CommandResult, error) {
	spec := s.Journal.Binding.Spec
	if !s.Closed || s.Alive || s.Retirement != nil || spec.Retire != nil || s.Journal.Installation != nil ||
		s.Journal.Result == nil || s.Journal.Result.Outcome != "unknown" ||
		(s.Gate != "dispatched" && s.Gate != "closed") || len(s.Journal.Commands) != 1 {
		return CommandResult{}, errors.New("APP_ORIGINAL_FAILURE_SOURCE_UNCONFIRMED")
	}
	c := s.Journal.Commands[0]
	intent, intentErr := time.Parse(time.RFC3339Nano, c.IntentAt)
	finished, finishedErr := time.Parse(time.RFC3339Nano, c.FinishedAt)
	if c.Number != 1 || !commandsClosed(s.Journal.Commands) || c.Signal != "" ||
		intentErr != nil || finishedErr != nil || finished.Before(intent) {
		return CommandResult{}, errors.New("APP_ORIGINAL_FAILURE_COMMAND_UNCONFIRMED")
	}
	if control := spec.Request.IOSAgentControl; spec.Request.Action == "ios-agent-control" &&
		spec.Device.Platform == "ios" && spec.Device.Kind == "physical" && control != nil &&
		(control.Stage == "return" || control.Stage == "install") {
		if spec.Request.Artifact != "" || len(s.Journal.Transactions) != 0 ||
			c.ErrorCode != "APP_COMMAND_RESULT_UNCONFIRMED" || c.ExitCode != 1 {
			return CommandResult{}, errors.New("APP_ORIGINAL_FAILURE_COMMAND_UNCONFIRMED")
		}
		return c, nil
	}
	if spec.Request.Action == "open-url" && spec.Device.Platform == "android" {
		// The Android context records the frozen shell target. It is not an
		// independent platform transaction such as a package installer session.
		device := s.Journal.Transactions["android-device-context"]
		if spec.Request.Artifact != "" || len(s.Journal.Transactions) != 1 || len(device) != 5 ||
			device["hardware"] == "" || device["hardware"] != spec.Device.PlatformIdentityRef || device["boot"] == "" || device["debugTarget"] == "" ||
			!androidIdentityNumber.MatchString(device["userId"]) || !androidIdentityNumber.MatchString(device["transportId"]) ||
			len(c.Args) != 4 || c.Args[0] != "-t" || c.Args[1] != device["transportId"] || c.Args[2] != "shell" ||
			!strings.HasPrefix(c.Args[3], "'am' 'start' '-W' '--user' '"+device["userId"]+"' ") ||
			c.ErrorCode != "APP_COMMAND_RESULT_UNCONFIRMED" || c.ExitCode != 1 {
			return CommandResult{}, errors.New("APP_ORIGINAL_FAILURE_COMMAND_UNCONFIRMED")
		}
		return c, nil
	}
	if (spec.Request.Action != "install" && spec.Request.Action != "launch") ||
		(spec.Request.Action == "install" && !filepath.IsAbs(spec.Request.Artifact)) ||
		(spec.Request.Action == "launch" && spec.Request.Artifact != "") || len(s.Journal.Transactions) != 0 || c.ErrorCode != "" || c.ExitCode != 0 {
		return CommandResult{}, errors.New("APP_ORIGINAL_FAILURE_COMMAND_UNCONFIRMED")
	}
	return c, nil
}

func validateFailureResolution(s Snapshot, r FailureResolution) error {
	c, err := OriginalFailureCommand(s)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(r.Binding, s.Journal.Binding) || !reflect.DeepEqual(c, r.Command) {
		return errors.New("APP_SOURCE_FAILURE_RESOLUTION_UNBOUND")
	}
	if r.Result.Outcome != "settled_error" || r.Result.Proof == "" || len(r.Result.Proof) > 4096 ||
		!failureCode.MatchString(r.Result.ErrorCode) || r.Result.At != c.FinishedAt {
		return errors.New("APP_SOURCE_FAILURE_RESULT_INVALID")
	}
	return nil
}

// ResolveFailure accepts only Authority's platform interpretation of the exact
// original complete command. Both the journal and the source identity are
// checked again under the dispatch gate lock before any append or closure.
func (m *Manager) ResolveFailure(ctx context.Context, b Binding, command CommandResult, result Result) (Snapshot, error) {
	dir, err := m.directory(b.Spec)
	if err != nil {
		return Snapshot{}, err
	}
	err = withGate(ctx, dir, func(gate string) (string, error) {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			return gate, err
		}
		r := FailureResolution{Binding: s.Journal.Binding, Command: command, Result: result}
		if err = validateFailureResolution(s, r); err != nil {
			return gate, err
		}
		if s.Resolution != nil {
			if !reflect.DeepEqual(*s.Resolution, r) {
				return gate, errors.New("APP_SOURCE_FAILURE_RESOLUTION_CONFLICT")
			}
		} else if err = writeJSON(dir, "resolution.json", r); err != nil {
			return gate, err
		}
		// If the Engine stops after the synced append, the same resolution can
		// finish closing this gate on restart without changing the journal.
		return "closed", nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return m.Inspect(ctx, b)
}

func readFailureResolution(dir string, s *Snapshot) error {
	var r FailureResolution
	if err := readJSON(dir, "resolution.json", &r); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := validateFailureResolution(*s, r); err != nil {
		return err
	}
	s.Resolution = &r
	return nil
}
