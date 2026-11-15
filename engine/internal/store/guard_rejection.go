package store

// A pure document guard rejects this transaction's preconditions. It has not
// attempted storage IO; SQL reads, writes, rollback and commit keep their own
// errors. Keep the original domain error available to the caller.
type guardRejection struct{ cause error }

func (e *guardRejection) Error() string { return e.cause.Error() }
func (e *guardRejection) Unwrap() error { return e.cause }

// A joined storage failure must not be hidden by a neighboring guard rejection.
// Only an entirely guard-rejected error chain has this classification.
func onlyGuardRejections(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := err.(*guardRejection); ok {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !onlyGuardRejections(cause) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return onlyGuardRejections(wrapped.Unwrap())
	}
	return false
}
