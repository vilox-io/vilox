package evidence

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// ExportFailure preserves the original failure and any independent retirement
// failure. Callers may close the original ArchiveID; they must not re-export
// to reconstruct an unconfirmed download.
type ExportFailure struct {
	Receipt      contracts.ExportFailureReceipt
	Cause        error
	CleanupError error
}

func (e *ExportFailure) Error() string { return errors.Join(e.Cause, e.CleanupError).Error() }
func (e *ExportFailure) Unwrap() []error {
	if e.CleanupError == nil {
		return []error{e.Cause}
	}
	return []error{e.Cause, e.CleanupError}
}
