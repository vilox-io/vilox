package store

// A pure document guard rejects this transaction's preconditions. It has not
// attempted storage IO; SQL reads, writes, rollback and commit keep their own
// errors. Keep the original domain error available to the caller.
type guardRejection struct{ cause error }

func (e *guardRejection) Error() string { return e.cause.Error() }
func (e *guardRejection) Unwrap() error { return e.cause }
