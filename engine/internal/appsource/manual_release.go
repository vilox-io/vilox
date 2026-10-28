package appsource

import (
	"context"
	"errors"
)

// CanManuallyRelease establishes local producer closure only. It never proves
// that an unknown remote effect succeeded, failed or stopped. Inspectable
// platform transactions must use their transaction recovery instead.
func CanManuallyRelease(s Snapshot) bool {
	return s.Closed && !s.Alive && s.Journal.Binding.Spec.Retire == nil &&
		s.Journal.Result != nil && s.Journal.Result.Outcome == "unknown" &&
		len(s.Journal.Commands) > 0 && commandsClosed(s.Journal.Commands) &&
		len(s.Journal.Transactions) == 0 && s.Journal.Installation == nil &&
		s.Retirement == nil && s.Resolution == nil && s.InstallationResolution == nil &&
		(s.Gate == "dispatched" || s.Gate == "closed")
}

// CloseForManualRelease closes only the gate of an already exited source.
// Authority must durably record the operator's decision before calling this.
// The original journal and unknown result remain unchanged.
func (m *Manager) CloseForManualRelease(ctx context.Context, b Binding) (Snapshot, error) {
	s, err := m.Inspect(ctx, b)
	if err != nil {
		return s, err
	}
	if !CanManuallyRelease(s) {
		return s, errors.New("APP_MANUAL_RELEASE_SOURCE_NOT_CLOSED")
	}
	dir, err := m.directory(b.Spec)
	if err != nil {
		return s, err
	}
	if err = withGate(ctx, dir, func(string) (string, error) { return "closed", nil }); err != nil {
		return s, err
	}
	return m.Inspect(ctx, b)
}
