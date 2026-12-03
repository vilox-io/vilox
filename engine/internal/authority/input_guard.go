package authority

import (
	"context"
)

func WithRecordingAdmission(ctx context.Context, workspace, recordingID string, revision int64) context.Context {
	return ctx
}
