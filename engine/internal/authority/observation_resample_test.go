package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// Obtain the typed error through the real native read decoder, rather than
// granting an arbitrary message permission to resample a capture.
func nativeReadError(t *testing.T, code string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		status := http.StatusInternalServerError
		if code == "NATIVE_OBSERVATION_BUSY" || code == "NATIVE_OBSERVATION_CAPTURE_CHANGED" || code == "NATIVE_OBSERVATION_SESSION_CHANGED" || code == "NATIVE_OBSERVATION_SESSION_STOPPING" {
			status = http.StatusConflict
		}
		if code == "NATIVE_OBSERVATION_REQUEST_INVALID" {
			status = http.StatusBadRequest
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(contracts.NativeReadError{Method: "observe", Code: code})
	}))
	defer server.Close()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(context.Background())
	err = agent.Call(context.Background(), "observe", map[string]any{}, &providers.RawObservation{})
	if providers.NativeReadFailureCode(err) != code {
		t.Fatal("read fixture did not produce the requested typed failure", err)
	}
	return err
}

type changingCaptureProvider struct {
	providers.Provider
	read          func(int) error
	calls, inputs int
	sequences     []string
}

func (p *changingCaptureProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	p.calls++
	if err := p.read(p.calls); err != nil {
		return providers.RawObservation{}, err
	}
	o, err := p.Provider.Observe(ctx, d, projection, options)
	if err == nil {
		p.sequences = append(p.sequences, o.CaptureSeq)
	}
	return o, err
}

func (p *changingCaptureProvider) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.inputs++
	return p.Provider.Execute(ctx, d, c)
}

func invalidatedCaptures(t *testing.T, a *Authority) []contracts.Event {
	t.Helper()
	events, err := a.Store.Events(context.Background(), 0, "w", 1000)
	if err != nil {
		t.Fatal(err)
	}
	var result []contracts.Event
	for _, event := range events {
		if event.Kind == "observation.capture_invalidated" {
			result = append(result, event)
		}
	}
	return result
}

func TestChangedNativeCaptureDiscardsWholeCaptureBeforePublishing(t *testing.T) {
	changed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	for _, failedRead := range []int{0, 1, 2} {
		t.Run(strconv.Itoa(failedRead), func(t *testing.T) {
			a, base, hold := setup(t)
			var invalidatedAt int64
			p := &changingCaptureProvider{Provider: base, read: func(call int) error {
				if call <= failedRead {
					invalidatedAt = time.Since(a.start).Nanoseconds()
					return changed
				}
				return nil
			}}
			a.providers[base.Platform()] = p
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			o, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil || !o.AfterSettled || p.calls != failedRead+1 || p.inputs != 0 {
				t.Fatal("capture did not recover without native input", err, p.calls, p.inputs)
			}
			start, err := strconv.ParseInt(o.StudioMonotonicStart, 10, 64)
			if err != nil || start <= invalidatedAt || o.CaptureSeq != p.sequences[len(p.sequences)-1] {
				t.Fatal("discarded capture or its timing reused", o.CaptureSeq, p.sequences, start, invalidatedAt)
			}
			for kind, count := range map[string]int{"observation": 1, "evidence": 2} {
				rows, err := a.Store.List(context.Background(), kind, "w")
				if err != nil || len(rows) != count {
					t.Fatal("invalidated capture published evidence", kind, len(rows), err)
				}
			}
			events := invalidatedCaptures(t, a)
			if len(events) != failedRead {
				t.Fatal("capture invalidation missing", events)
			}
			for _, event := range events {
				data, ok := event.Data.(map[string]any)
				if !ok || event.WorkspaceID != "w" || event.SubjectID != hold.HoldID || data["code"] != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
					t.Fatal("capture invalidation not recorded in its workspace", events)
				}
			}
			if err := a.CurrentObservation(context.Background(), "w", hold.HoldID, o); err != nil {
				t.Fatal("fresh bookended capture not admissible", err)
			}
		})
	}
}

func TestChangingCaptureWithoutDeadlineIsOneShotAndNeverPublishesPartialEvidence(t *testing.T) {
	changed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	a, base, hold := setup(t)
	p := &changingCaptureProvider{Provider: base, read: func(int) error { return changed }}
	a.providers[base.Platform()] = p
	_, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if ObservationFailureCode(err) != "OBSERVATION_CAPTURE_CHANGED" || p.calls != 1 || p.inputs != 0 || len(invalidatedCaptures(t, a)) != 1 {
		t.Fatal("one-shot changing capture repeated or lost diagnostics", err, p.calls, p.inputs)
	}
	for _, kind := range []string{"observation", "evidence"} {
		rows, err := a.Store.List(context.Background(), kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("inconsistent read published partial data", kind, len(rows), err)
		}
	}
}

func TestCaptureResamplingDoesNotHideFailuresCancellationOrInputChanges(t *testing.T) {
	for _, code := range []string{"NATIVE_OBSERVATION_CAPTURE_FAILED", "NATIVE_OBSERVATION_TRANSPORT_FAILED", "NATIVE_OBSERVATION_BINDING_FAILED", "NATIVE_OBSERVATION_SESSION_CHANGED", "untyped-changed"} {
		t.Run(code, func(t *testing.T) {
			a, base, hold := setup(t)
			failure := errors.New("NATIVE_OBSERVATION_CAPTURE_CHANGED")
			if code != "untyped-changed" {
				failure = nativeReadError(t, code)
			}
			p := &changingCaptureProvider{Provider: base, read: func(int) error { return failure }}
			a.providers[base.Platform()] = p
			_, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if (code != "NATIVE_OBSERVATION_TRANSPORT_FAILED" && !errors.Is(err, failure) || code == "NATIVE_OBSERVATION_TRANSPORT_FAILED" && ObservationFailureCode(err) != "OBSERVATION_CONNECTION_INTERRUPTED") || p.calls != 1 || p.inputs != 0 || len(invalidatedCaptures(t, a)) != 0 {
				t.Fatal("unproven capture change was retried", err, p.calls, p.inputs)
			}
		})
	}
	changed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	t.Run("cancelled", func(t *testing.T) {
		a, base, hold := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := &changingCaptureProvider{Provider: base, read: func(int) error { cancel(); return changed }}
		a.providers[base.Platform()] = p
		_, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		if !errors.Is(err, context.Canceled) || p.calls != 1 || p.inputs != 0 {
			t.Fatal("cancelled capture resampled", err, p.calls, p.inputs)
		}
	})
	t.Run("cancelled-after-native-capture", func(t *testing.T) {
		a, base, hold := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := &changingCaptureProvider{Provider: base, read: func(int) error { cancel(); return nil }}
		a.providers[base.Platform()] = p
		_, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		if !errors.Is(err, context.Canceled) || p.calls != 1 || p.inputs != 0 {
			t.Fatal("capture published after cancellation", err, p.calls, p.inputs)
		}
	})
	t.Run("input-waits-for-invalidated-capture", func(t *testing.T) {
		a, base, hold := setup(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		start, finished := make(chan struct{}), make(chan struct{})
		inputResult := make(chan error, 1)
		go func() {
			defer close(finished)
			select {
			case <-start:
				_, err := a.Input(ctx, "w", hold.HoldID, "", "during-capture", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
				inputResult <- err
			case <-ctx.Done():
			}
		}()
		defer func() { cancel(); <-finished }()
		p := &changingCaptureProvider{Provider: base, read: func(call int) error {
			if call == 1 {
				close(start)
				return changed
			}
			return nil
		}}
		a.providers[base.Platform()] = p
		o, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		if err != nil || !o.AfterSettled {
			t.Fatal("queued input interleaved with capture resampling", err, o.AfterSettled)
		}
		select {
		case err = <-inputResult:
			if err != nil || p.inputs != 1 || p.calls != 2 {
				t.Fatal("queued input failed or capture/input repeated", err, p.inputs, p.calls)
			}
		case <-ctx.Done():
			t.Fatal("queued input did not finish", ctx.Err())
		}
		if err = a.CurrentObservation(ctx, "w", hold.HoldID, o); err == nil {
			t.Fatal("capture preceding a settled input remained admissible")
		}
	})
}
