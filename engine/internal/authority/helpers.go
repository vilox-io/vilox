package authority

// Error carries the public error code for callers that used the former input
// admission type. It has no settlement or ownership behavior.
type Error struct {
	Code        string
	InputID     string
	Settlement  string
	NotAdmitted bool
	Cause       error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }
