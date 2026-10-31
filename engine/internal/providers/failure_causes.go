package providers

import (
	"regexp"
)

var publicCauseCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,79}$`)

// CodedCause preserves a stable boundary code and its diagnostic cause without
// exposing command output as the public error message.
type CodedCause struct {
	Code  string
	Cause error
}

func (e *CodedCause) Error() string { return e.Code }
func (e *CodedCause) Unwrap() error { return e.Cause }

// FailureCauses preserves internal error wrappers and joined failures for owned
// diagnostic records. These details are not native completion proof or a public
// error code, and do not determine whether an operation may be replayed.
func FailureCauses(cause error) []string {
	causes := []string{}
	pending := []error{cause}
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		causes = append(causes, current.Error())
		switch wrapped := current.(type) {
		case interface{ Unwrap() []error }:
			pending = append(pending, wrapped.Unwrap()...)
		case interface{ Unwrap() error }:
			if child := wrapped.Unwrap(); child != nil {
				pending = append(pending, child)
			}
		}
	}
	return causes
}

// FailureCodes is the public/report projection of an internal error chain.
// Arbitrary provider text can contain App content, command output or paths and
// must never be copied into a sealed report. Stable uppercase contract codes
// remain useful; everything else becomes a bounded generic cause code.
func FailureCodes(cause error) []string {
	if cause == nil {
		return []string{"CAUSE_UNAVAILABLE"}
	}
	result := []string{}
	seen := map[string]bool{}
	queue := []error{cause}
	for len(queue) > 0 && len(result) < 8 {
		current := queue[0]
		queue = queue[1:]
		code := current.Error()
		if !publicCauseCode.MatchString(code) {
			code = "CAUSE_UNAVAILABLE"
		}
		if !seen[code] {
			seen[code] = true
			result = append(result, code)
		}
		switch wrapped := current.(type) {
		case interface{ Unwrap() []error }:
			queue = append(queue, wrapped.Unwrap()...)
		case interface{ Unwrap() error }:
			if child := wrapped.Unwrap(); child != nil {
				queue = append(queue, child)
			}
		}
	}
	if len(result) == 0 {
		return []string{"CAUSE_UNAVAILABLE"}
	}
	return result
}
