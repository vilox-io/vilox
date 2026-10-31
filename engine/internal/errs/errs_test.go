package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestCodeOf(t *testing.T) {
	cause := errors.New("disk full")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errors.New("FORBIDDEN"), "FORBIDDEN"},
		{fmt.Errorf("FORBIDDEN: %s", "run"), "FORBIDDEN"},
		{fmt.Errorf("MOCK_SCOPE_INVALID login: %w", cause), "MOCK_SCOPE_INVALID"},
		{fmt.Errorf("NATIVE_EXECUTION_INTERRUPTED: durable state unavailable: %w", cause), "NATIVE_EXECUTION_INTERRUPTED"},
		{errors.Join(errors.New("RUN_CANCELLED"), cause), "RUN_CANCELLED"},
		{errors.New("unsupported platform"), ""},
		{errors.New("Forbidden"), ""},
		{errors.New("X"), ""},
		{errors.New("open /tmp/x: no such file"), ""},
	} {
		if got := CodeOf(tc.err); got != tc.want {
			t.Errorf("CodeOf(%q) = %q, want %q", fmt.Sprint(tc.err), got, tc.want)
		}
	}
	if !HasCode(fmt.Errorf("GOAL_NO_PROGRESS: %w", cause), "GOAL_NO_PROGRESS") {
		t.Fatal("wrapped code not recognised")
	}
}
