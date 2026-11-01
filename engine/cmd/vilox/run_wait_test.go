package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

type runWaitCaller func(context.Context, string, string, map[string]any) (json.RawMessage, error)

func (f runWaitCaller) Call(ctx context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
	return f(ctx, method, workspace, params)
}

func TestRunWaitHasOnlyCallerDeadlineAndReturnsSealedVerdict(t *testing.T) {
	count := 0
	caller := runWaitCaller(func(ctx context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
		if _, ok := ctx.Deadline(); ok {
			t.Fatal("wait inserted a deadline")
		}
		if method != "run.status" || workspace != "one" || params["runId"] != "run-one" {
			t.Fatal(method, workspace, params)
		}
		count++
		if count == 1 {
			return json.RawMessage(`{"runId":"run-one"}`), nil
		}
		return json.RawMessage(`{"runId":"run-one","sealedAt":"sealed","verdict":{"headline":"fail","exitCode":1}}`), nil
	})
	raw, err := waitForRun(context.Background(), caller, "one", json.RawMessage(`{"runId":"run-one"}`))
	var run contracts.Run
	if err != nil || json.Unmarshal(raw, &run) != nil || run.Verdict.ExitCode != 1 || count != 2 {
		t.Fatal(string(raw), err, count)
	}
}

func TestRunWaitDeadlineCancelsRealRPCAndRetainsRunLocator(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	ctx, stop := context.WithTimeout(context.Background(), 75*time.Millisecond)
	defer stop()
	raw, err := waitForRun(ctx, c, "one", json.RawMessage(`{"runId":"run-deadline"}`))
	if !errors.Is(err, context.DeadlineExceeded) || cliErrorExit(err) != 124 {
		t.Fatal(err, cliErrorExit(err))
	}
	var output bytes.Buffer
	writeRunWaitError(&output, raw, err)
	var failure struct {
		RunID string `json:"runId"`
		Error any    `json:"error"`
	}
	if json.Unmarshal(output.Bytes(), &failure) != nil || failure.RunID != "run-deadline" || failure.Error == nil {
		t.Fatal(output.String())
	}
	select {
	case <-started:
	default:
		t.Fatal("RPC was not actually dispatched")
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("deadline did not cancel RPC")
	}
}

func TestRunWaitRejectsAnotherRunsStatus(t *testing.T) {
	caller := runWaitCaller(func(context.Context, string, string, map[string]any) (json.RawMessage, error) {
		return json.RawMessage(`{"runId":"another","sealedAt":"sealed"}`), nil
	})
	raw, err := waitForRun(context.Background(), caller, "one", json.RawMessage(`{"runId":"original"}`))
	if !errors.Is(err, errRunResponseInvalid) || cliErrorExit(err) != 70 || !strings.Contains(string(raw), "original") {
		t.Fatal(string(raw), err)
	}
}

func TestRunWaitSignalHelper(t *testing.T) {
	socket := os.Getenv("VILOX_WAIT_SIGNAL_HELPER")
	if socket == "" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := client.New(socket, "")
	raw, err := waitForRun(ctx, c, "one", json.RawMessage(`{"runId":"signal-run"}`))
	if err == nil {
		os.Exit(70)
	}
	writeRunWaitError(os.Stdout, raw, err)
	os.Exit(cliErrorExit(err))
}

func TestRunWaitCtrlCCancelsRealRPCAndExits130(t *testing.T) {
	var requests atomic.Int32
	started, cancelled := make(chan struct{}), make(chan struct{})
	c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		requests.Add(1)
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	command := exec.Command(os.Args[0], "-test.run=^TestRunWaitSignalHelper$")
	command.Env = append(os.Environ(), "VILOX_WAIT_SIGNAL_HELPER="+c.Socket)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start real wait RPC")
	}
	if err := command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 130 || !strings.Contains(output.String(), `"runId":"signal-run"`) {
			t.Fatal(err, output.String())
		}
	case <-time.After(5 * time.Second):
		_ = command.Process.Kill()
		<-done
		t.Fatal("Ctrl-C did not terminate wait")
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl-C did not cancel RPC")
	}
	if requests.Load() != 1 {
		t.Fatal("waiting replayed or cancelled the engine run", requests.Load())
	}
}

func TestCLIErrorExitUsesCanonicalCodeAndContext(t *testing.T) {
	for _, test := range []struct {
		code string
		want int
	}{
		{"INVALID_METHOD_PARAMETERS", 64}, {"DEFINITION_MISMATCH", 64}, {"AUTHOR_EXECUTION_ERROR", 64},
		{"FORBIDDEN", 77}, {"UNAUTHENTICATED", 77}, {"CREDENTIAL_EXPIRED", 77}, {"CREDENTIAL_REVOKED", 77}, {"DEVICE_BUSY", 69}, {"STUDIO_UNREACHABLE", 69}, {"ATTEMPT_CANCELLED", 130},
		{"UNRECOGNIZED_CODE", 69},
	} {
		err := &client.CallError{APIError: contracts.APIError{Code: test.code, Message: "INVALID_METHOD_PARAMETERS FORBIDDEN"}}
		if got := cliErrorExit(err); got != test.want {
			t.Fatal(test.code, got, test.want)
		}
	}
	if cliErrorExit(errors.Join(errors.New("cleanup"), context.Canceled)) != 130 || cliErrorExit(context.DeadlineExceeded) != 124 {
		t.Fatal("caller lifetime lost")
	}
}

func TestCLISealedVerdictMapsStructuredAuthorAndEnvironmentCategories(t *testing.T) {
	for _, tc := range []struct {
		headline, flag, code, cause string
		engine, want                int
	}{
		{headline: "pass", engine: 0, want: 0},
		{headline: "fail", engine: 1, want: 1},
		{headline: "flaky", engine: 4, want: 1},
		{headline: "flaky", engine: 0, want: 0},
		{headline: "incomplete", engine: 3, want: 69},
		{headline: "undetermined", engine: 2, want: 69},
		{headline: "incomplete", flag: "cancelled", engine: 3, want: 130},
		{headline: "undetermined", code: "AUTHOR_EXECUTION_ERROR", engine: 2, want: 64},
		{headline: "undetermined", code: "AUTHOR_EXECUTION_ERROR", cause: "MODEL_UNAVAILABLE", engine: 2, want: 69},
		{headline: "undetermined", code: "MODEL_UNAVAILABLE", engine: 2, want: 69},
		{headline: "undetermined", code: "AUTHOR_REGISTRATION_ERROR", engine: 2, want: 64},
	} {
		t.Run(tc.headline+tc.code+tc.cause+tc.flag, func(t *testing.T) {
			run := contracts.Run{RunID: "run", Verdict: contracts.Verdict{Headline: tc.headline, ExitCode: int64(tc.engine), Flags: []string{tc.flag}}}
			caller := runWaitCaller(func(_ context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
				if tc.engine == 0 || tc.flag == "cancelled" {
					t.Fatal("read details without need")
				}
				if method != "run.details" || workspace != "ws" || params["runId"] != "run" {
					t.Fatal(method, workspace, params)
				}
				raw, _ := json.Marshal(map[string]any{"run": run, "attempts": []contracts.Attempt{{AuthorFailures: []contracts.AuthorFailure{{Code: tc.code, CauseCode: tc.cause, Message: "AUTHOR_EXECUTION_ERROR MODEL_UNAVAILABLE"}}}}})
				return raw, nil
			})
			exit, err := runVerdictExit(context.Background(), caller, "ws", run)
			if err != nil || exit != tc.want {
				t.Fatal(exit, err, tc.want)
			}
		})
	}
}
