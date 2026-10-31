package lifecycle

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
)

type RunEvent struct {
	Kind     string
	DeviceID string
	Attempt  contracts.Attempt
	Failure  contracts.RunDeviceFailure
}

// ApplyRun is the only live run transition model. Cancellation is monotonic and
// attempt registration is part of the same transaction as the attempt document.
func ApplyRun(r contracts.Run, event RunEvent) (contracts.Run, error) {
	if r.SealedAt != "" {
		if event.Kind == "cancel" || event.Kind == "cancel_device" {
			return r, nil
		}
		return r, errors.New("RUN_SEALED")
	}
	selected := false
	for _, id := range r.DeviceIDs {
		if id == event.DeviceID {
			selected = true
		}
	}
	switch event.Kind {
	case "start":
		if !r.CancelRequested {
			r.Lifecycle = "running"
		}
	case "cancel":
		r.CancelRequested = true
		r.Lifecycle = "stopping"
	case "cancel_device":
		if !selected {
			return r, errors.New("DEVICE_NOT_IN_RUN")
		}
		for _, id := range r.CancelledDeviceIDs {
			if id == event.DeviceID {
				return r, nil
			}
		}
		r.CancelledDeviceIDs = append(append([]string{}, r.CancelledDeviceIDs...), event.DeviceID)
	case "device_failed":
		if !selected || event.Failure.DeviceID != event.DeviceID || contracts.Validate("RunDeviceFailure", event.Failure) != nil {
			return r, errors.New("RUN_DEVICE_FAILURE_INVALID")
		}
		failure := event.Failure
		failure.Causes = append([]string{}, failure.Causes...)
		r.DeviceFailures = append(append([]contracts.RunDeviceFailure{}, r.DeviceFailures...), failure)
	case "register_attempt":
		if !selected || event.Attempt.RunID != r.RunID || event.Attempt.DefinitionHash != r.DefinitionHash || event.Attempt.DeviceID != event.DeviceID {
			return r, errors.New("ATTEMPT_RUN_IDENTITY_MISMATCH")
		}
		if r.CancelRequested {
			return r, errors.New("RUN_CANCELLED")
		}
		for _, id := range r.CancelledDeviceIDs {
			if id == event.DeviceID {
				return r, errors.New("RUN_DEVICE_CANCELLED")
			}
		}
		for _, id := range r.AttemptIDs {
			if id == event.Attempt.AttemptID {
				return r, errors.New("ATTEMPT_ALREADY_REGISTERED")
			}
		}
		r.AttemptIDs = append(append([]string{}, r.AttemptIDs...), event.Attempt.AttemptID)
	default:
		return r, errors.New("UNKNOWN_RUN_TRANSITION")
	}
	return r, nil
}
