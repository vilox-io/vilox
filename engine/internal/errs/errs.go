// Package errs extracts the public error code carried by an error.
//
// Engine errors use an UPPER_SNAKE code as the leading token of their text,
// optionally followed by detail: "FORBIDDEN", "FORBIDDEN: run",
// "MOCK_SCOPE_INVALID: <cause>". The code is the stable public contract; the
// detail is diagnostic only and must never change the code.
package errs

import "strings"

const maxCodeLength = 80

// CodeOf returns the leading UPPER_SNAKE code of err's text, or "" when the
// text does not start with one. errors.Join output yields its first code.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	end := strings.IndexAny(text, ": \n\r\t")
	if end < 0 {
		end = len(text)
	}
	if code := text[:end]; IsCode(code) {
		return code
	}
	return ""
}

// HasCode reports whether err carries exactly this public code, including when
// the producer appended detail or wrapped the cause with fmt.Errorf("CODE: %w").
func HasCode(err error, code string) bool {
	return err != nil && CodeOf(err) == code
}

// IsCode reports whether s has the shape of a public error code.
func IsCode(s string) bool {
	if len(s) < 2 || len(s) > maxCodeLength || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Detail returns the diagnostic text following the leading public code, or
// the whole text when no code leads it. The detail never changes the code.
func Detail(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	code := CodeOf(err)
	if code == "" {
		return text
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text, code), ":"))
}

// CaseCreatedError tells an in-process caller it owns the newly linked file
// even though the subsequent read or attribution failed.
type CaseCreatedError struct{ Cause error }

func (e *CaseCreatedError) Error() string { return e.Cause.Error() }
func (e *CaseCreatedError) Unwrap() error { return e.Cause }
