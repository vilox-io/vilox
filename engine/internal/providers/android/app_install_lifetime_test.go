package android

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

type appInstallLifetimeRecorder struct {
	*appInstallRecorder
	t                 *testing.T
	deadline, started time.Time
	writes, commits   int
	uploadErr         error
}

func (r *appInstallLifetimeRecorder) checkDeadline(ctx context.Context, command providers.Command) {
	r.t.Helper()
	actual, ok := ctx.Deadline()
	computedAt := r.deadline.Add(-command.Timeout)
	if !ok || actual != r.deadline || command.Timeout <= 0 || computedAt.Before(r.started) || computedAt.After(time.Now()) {
		r.t.Fatal("installation stage replaced its admitted deadline", actual, command.Timeout)
	}
}

func (r *appInstallLifetimeRecorder) Run(ctx context.Context, command providers.Command) ([]byte, error) {
	if strings.Contains(command.Args[len(command.Args)-1], "'install-commit'") {
		r.commits++
		r.checkDeadline(ctx, command)
	}
	return r.appInstallRecorder.Run(ctx, command)
}

func (r *appInstallLifetimeRecorder) RunFile(ctx context.Context, command providers.Command, path string) ([]byte, error) {
	r.writes++
	r.checkDeadline(ctx, command)
	if r.uploadErr != nil {
		return nil, r.uploadErr
	}
	return r.appInstallRecorder.RunFile(ctx, command, path)
}

func TestGenericAppUploadAndCommitShareOriginalDeadline(t *testing.T) {
	for _, budget := range []time.Duration{3 * time.Minute, 35 * time.Second} {
		t.Run(budget.String(), func(t *testing.T) {
			p, artifact, recorder := appInstallFixture(t, "success")
			deadline := time.Now().Add(budget)
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			commands := &appInstallLifetimeRecorder{appInstallRecorder: recorder, t: t, deadline: deadline, started: time.Now()}
			proof, err := p.ExecuteApp(ctx, lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, commands)
			if err != nil || proof == "" || commands.writes != 1 || commands.commits != 1 {
				t.Fatal("lost completion or repeated installation", proof, err, commands.writes, commands.commits)
			}
		})
	}
}

func TestGenericAppFailedUploadKeepsSessionWithoutCommitOrReplay(t *testing.T) {
	p, artifact, recorder := appInstallFixture(t, "success")
	deadline := time.Now().Add(3 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	commands := &appInstallLifetimeRecorder{appInstallRecorder: recorder, t: t, deadline: deadline, started: time.Now(),
		uploadErr: &providers.CommandError{ExitCode: -1, ContextErr: context.DeadlineExceeded, OutputComplete: true}}
	proof, err := p.ExecuteApp(ctx, lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, commands)
	var rejected *providers.AppRejected
	if err == nil || err.Error() != "ANDROID_INSTALL_SESSION_WRITE_UNCONFIRMED" || errors.As(err, &rejected) || proof != "" || commands.writes != 1 || commands.commits != 0 {
		t.Fatal("unconfirmed upload was accepted, replayed or followed by commit", proof, err, commands.writes, commands.commits)
	}
	effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects"))
	if recorder.transaction["sessionId"] != "73" || string(effects) != "create\n" {
		t.Fatal("original installer session was erased or abandoned", recorder.transaction, string(effects))
	}
}

func TestGenericAppInstallRequiresDeadlineBeforeCreatingSession(t *testing.T) {
	p, artifact, recorder := appInstallFixture(t, "success")
	proof, err := p.ExecuteApp(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, recorder)
	var rejected *providers.AppRejected
	if !errors.As(err, &rejected) || err.Error() != "ANDROID_INSTALL_DEADLINE_REQUIRED" || proof != "" {
		t.Fatal(proof, err)
	}
	if effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects")); len(effects) != 0 || recorder.transaction != nil {
		t.Fatal("unbounded installation created a platform session", string(effects), recorder.transaction)
	}
}
