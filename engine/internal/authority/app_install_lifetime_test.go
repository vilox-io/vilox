package authority

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

func TestAppInstallAdmissionOwnsBulkTransferDeadline(t *testing.T) {
	a, manager := appManagement(t)
	a.lifecycleSettle = 17 * time.Second
	artifact := filepath.Join(t.TempDir(), "example.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	var admitted time.Time
	manager.identity = func(ctx context.Context, _ string) (string, error) {
		var bounded bool
		admitted, bounded = ctx.Deadline()
		if !bounded {
			t.Error("package preparation lost the admitted deadline")
		}
		return "example.app", nil
	}
	started := time.Now()
	request := providers.AppRequest{Action: "install", Artifact: artifact}
	op, err := a.ManageApp(context.Background(), "", "principal", "original-install", "device", request)
	deadline, parseErr := time.Parse(time.RFC3339Nano, op.Deadline)
	if err != nil || parseErr != nil || op.State != "settled_ok" || manager.calls() != 1 {
		t.Fatal(op, err, parseErr)
	}
	if deadline.Before(started.Add(15*time.Minute)) || deadline.After(time.Now().Add(15*time.Minute)) || !deadline.Equal(admitted) {
		t.Fatal("bulk transfer received a UI/caller deadline or renewed it", deadline, admitted)
	}
	again, err := a.ManageApp(context.Background(), "", "principal", "original-install", "device", request)
	if err != nil || again.Deadline != op.Deadline || manager.calls() != 1 {
		t.Fatal("reading original admission renewed or replayed installation", again, err)
	}

	started = time.Now()
	op, err = a.ManageApp(context.Background(), "", "principal", "following-launch", "device", providers.AppRequest{Action: "launch", AppID: "example.app"})
	deadline, parseErr = time.Parse(time.RFC3339Nano, op.Deadline)
	if err != nil || parseErr != nil || op.State != "settled_ok" || manager.calls() != 2 || deadline.Before(started.Add(17*time.Second)) || deadline.After(time.Now().Add(17*time.Second)) {
		t.Fatal("ordinary lifecycle action acquired the bulk-install deadline", op, err, parseErr)
	}
}
