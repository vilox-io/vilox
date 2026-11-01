package netplane

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func nativeObservationAttempt(t *testing.T) (*androidCaptureFixture, contracts.Binding, contracts.AndroidNetworkCapture) {
	t.Helper()
	f, b := attemptAndroidCaptureNet(t)
	c := startAndroidAttempt(t, f, b)
	t.Cleanup(func() {
		f.native.mu.Lock()
		f.native.before, f.native.badEvents, f.native.unknownStatus = nil, false, false
		f.native.offline = map[string]bool{}
		f.native.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := f.n.AndroidCapture.CloseAttempt(ctx, "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
			t.Error("native fixture did not retire through the formal owner", err)
		}
	})
	return f, b, c
}

func publishNativeObservationEvent(f *androidCaptureFixture, c contracts.AndroidNetworkCapture, gap bool) {
	raw := `{"kind":"tcp_observed","destination":{"protocol":"http"}}`
	if gap {
		raw = `{"kind":"udp_failed"}`
	}
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	f.native.events[1].EventJson, f.native.events[1].Sha256 = raw, digest.Hash([]byte(raw))
	r := f.native.results[c.CaptureID]
	r.EventHighWatermark = "2"
	f.native.results[c.CaptureID] = r
}

func nativeObservationProxyRequest(t *testing.T, f *androidCaptureFixture, b contracts.Binding) {
	t.Helper()
	s := f.session
	s.Address = runAddress(t, f.n, b)
	client := proxyClient(t, s)
	defer client.CloseIdleConnections()
	response, err := client.Get("http://fixture.invalid/native-observation")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if err != nil || closeErr != nil || response.StatusCode != 200 {
		t.Fatal("actual proxy request failed", response.StatusCode, err, closeErr)
	}
}

func prepareNativeObservationRequest(t *testing.T, f *androidCaptureFixture, b contracts.Binding) {
	t.Helper()
	registerMock(t, f.n, b.BindingID, Rule{ID: "native-observation", Path: "/native-observation", Action: "mock", Status: 200, Body: "actual host flow"})
	nativeObservationProxyRequest(t, f, b)
	value, err := f.n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(1), TimeoutMs: networkNumber(1000)})
	if err != nil || value.Count != 1 || !value.Complete {
		t.Fatal("normal native capture/proxy chain did not produce complete request", value, err)
	}
}

func TestAttemptNativeCaptureGapAfterSQLCannotProveAbsenceOrExactCount(t *testing.T) {
	for _, mode := range []string{"absence", "exact-count", "observe"} {
		t.Run(mode, func(t *testing.T) {
			f, b, c := nativeObservationAttempt(t)
			if mode == "exact-count" {
				prepareNativeObservationRequest(t, f, b)
			}
			var once sync.Once
			f.native.mu.Lock()
			f.native.before = func(kind string, _ any) {
				if kind == "status" {
					once.Do(func() { publishNativeObservationEvent(f, c, true) })
				}
			}
			f.native.mu.Unlock()
			if mode == "observe" {
				value, err := f.n.ObserveAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)})
				if err != nil || value.Complete || len(value.Requests) != 0 {
					t.Fatal("SQL snapshot hid native gap published by the later barrier", value, err)
				}
				rows, err := f.n.DB.Events(t.Context(), value.AfterSeq, "w", 100)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, event := range rows {
					found = found || event.Kind == "network.capture_gap" && event.SubjectID == b.BindingID
				}
				if !found {
					t.Fatal("fixture gap did not occur after the frozen SQL cursor")
				}
			} else {
				times, want := int64(0), int64(0)
				if mode == "exact-count" {
					times, want = 1, 1
				}
				value, err := f.n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: &times, TimeoutMs: networkNumber(0)})
				if err != nil || value.Complete || value.Count != want {
					t.Fatal("native journal loss passed absence/exact count", value, err)
				}
			}
			r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
			if err != nil || r.Capture.EventAfter != "2" || r.Capture.EventHigh != "2" || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
				t.Fatal("barrier did not drain only the original native capture", r, err)
			}
		})
	}
}

func TestAttemptNativeObservationCatchesFlowDuringSyncAndRepeatsBarrier(t *testing.T) {
	for _, secondGap := range []bool{false, true} {
		t.Run(strconv.FormatBool(secondGap), func(t *testing.T) {
			f, b, c := nativeObservationAttempt(t)
			registerMock(t, f.n, b.BindingID, Rule{ID: "native-observation", Path: "/native-observation", Action: "mock", Status: 200, Body: "actual host flow"})
			var statuses atomic.Int64
			f.native.mu.Lock()
			f.native.before = func(kind string, _ any) {
				if kind != "status" {
					return
				}
				switch statuses.Add(1) {
				case 1:
					nativeObservationProxyRequest(t, f, b)
				case 2:
					if secondGap {
						publishNativeObservationEvent(f, c, true)
					}
				}
			}
			f.native.mu.Unlock()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			value, err := f.n.ObserveAttempt(ctx, "w", b.BindingID, contracts.AttemptNetObserveParams{})
			if err != nil || len(value.Requests) != 1 || value.Complete == secondGap || statuses.Load() < 2 {
				t.Fatal("flow wake was lost or later native journal was not synchronized", value, err, statuses.Load())
			}
		})
	}
}

func TestAttemptNativeBarrierChecksGapBeyondFirstLaterHostPublication(t *testing.T) {
	f, b, c := nativeObservationAttempt(t)
	registerMock(t, f.n, b.BindingID, Rule{ID: "native-observation", Path: "/native-observation", Action: "mock", Status: 200, Body: "actual host flow"})
	var once sync.Once
	f.native.mu.Lock()
	f.native.before = func(kind string, _ any) {
		if kind == "status" {
			once.Do(func() {
				nativeObservationProxyRequest(t, f, b)
				nativeObservationProxyRequest(t, f, b)
				publishNativeObservationEvent(f, c, true)
			})
		}
	}
	f.native.mu.Unlock()
	value, err := f.n.ObserveAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)})
	if err != nil || value.Complete || len(value.Requests) != 0 || value.ReadAt == "" {
		t.Fatal("later host publications truncated gap verification or changed the frozen result", value, err)
	}
	changes, _, more, err := f.n.DB.NetworkFlowChanges(t.Context(), "w", b.BindingID, value.AfterSeq, 1)
	if err != nil || len(changes) != 1 || !more {
		t.Fatal("fixture did not put two host publications before the native gap", changes, more, err)
	}
	gap, err := f.n.DB.NetworkCaptureGap(t.Context(), "w", b.BindingID, 0, changes[0].Sequence)
	if err != nil || gap {
		t.Fatal("fixture gap was not strictly later than the first host publication", gap, err)
	}
}

func TestAttemptNativeBarrierRevalidatesAttemptAfterStatus(t *testing.T) {
	f, b, _ := nativeObservationAttempt(t)
	var once sync.Once
	f.native.mu.Lock()
	f.native.before = func(kind string, _ any) {
		if kind == "status" {
			once.Do(func() {
				var run contracts.Run
				if _, err := f.n.DB.GetInWorkspace(t.Context(), "run", b.OwnerID, "w", &run); err != nil {
					t.Error(err)
					return
				}
				run.CancelRequested = true
				if err := f.n.DB.Put(t.Context(), "run", b.OwnerID, "w", run); err != nil {
					t.Error(err)
				}
			})
		}
	}
	f.native.mu.Unlock()
	value, err := f.n.ObserveAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)})
	if err == nil || value.Complete {
		t.Fatal("attempt cancellation during native read returned complete facts", value, err)
	}
}

func TestAttemptNativeIdleJournalPersistenceCannotWakeItself(t *testing.T) {
	f, b, c := nativeObservationAttempt(t)
	before := f.native.count("status")
	var once sync.Once
	f.native.mu.Lock()
	f.native.before = func(kind string, _ any) {
		if kind == "status" {
			once.Do(func() { publishNativeObservationEvent(f, c, false) })
		}
	}
	f.native.mu.Unlock()
	value, err := f.n.ObserveAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(150)})
	if !errors.Is(err, context.DeadlineExceeded) || value.Complete || len(value.Requests) != 0 || f.native.count("status")-before != 1 {
		t.Fatal("native journal persistence self-woke or idle expiry claimed final native coverage", value, err, f.native.count("status")-before)
	}
}

func TestAttemptNativeUnavailableOrStoppedCaptureCannotProveAbsence(t *testing.T) {
	for _, mode := range []string{"offline", "unknown", "closed", "invalid-journal"} {
		t.Run(mode, func(t *testing.T) {
			f, b, c := nativeObservationAttempt(t)
			f.native.mu.Lock()
			switch mode {
			case "offline":
				f.native.offline[c.CaptureID] = true
			case "unknown":
				f.native.unknownStatus = true
			case "closed":
				r := f.native.results[c.CaptureID]
				r.State, r.TunClosed, r.ProducersRetired = "closed", true, true
				f.native.results[c.CaptureID] = r
			case "invalid-journal":
				r := f.native.results[c.CaptureID]
				r.EventHighWatermark = "2"
				f.native.results[c.CaptureID] = r
				f.native.badEvents = true
			}
			f.native.mu.Unlock()
			value, err := f.n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(0), TimeoutMs: networkNumber(0)})
			if err == nil || value.Complete || value.Count != 0 || f.native.count("stop") != 0 || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
				t.Fatal("unconfirmed native capture proved request absence or replayed mutation", value, err)
			}
		})
	}
}

func TestAttemptNativeBarrierDeadlineRetainsExactHostFactsButNotCompleteness(t *testing.T) {
	f, b, _ := nativeObservationAttempt(t)
	prepareNativeObservationRequest(t, f, b)
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	f.native.mu.Lock()
	f.native.before = func(kind string, _ any) {
		if kind == "status" {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
	}
	f.native.mu.Unlock()
	value, err := f.n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(1), TimeoutMs: networkNumber(150)})
	close(release)
	select {
	case <-entered:
	default:
		t.Fatal("deadline fixture never reached actual native status")
	}
	if !errors.Is(err, context.DeadlineExceeded) || value.Complete || value.Count != 1 || value.ReadAt == "" {
		t.Fatal("native status exceeded original budget or preserved Complete after interrupted journal barrier", value, err)
	}
}

func TestAttemptNativeBarrierRejectsCrossAttemptIndexBeforeDispatch(t *testing.T) {
	f, b, c := nativeObservationAttempt(t)
	r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	foreign := r.Ownership
	foreign.AttemptID = "foreign-attempt"
	if err := f.n.DB.Put(t.Context(), "android_attempt_capture", b.AttemptID, "w", androidAttemptCapture{CaptureID: c.CaptureID, Ownership: foreign}); err != nil {
		t.Fatal(err)
	}
	before := f.native.count("status")
	value, err := f.n.ObserveAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)})
	if err == nil || value.Complete || f.native.count("status") != before {
		t.Fatal("foreign attempt ownership reached native status or returned Complete", value, err)
	}
	if err := f.n.DB.Put(t.Context(), "android_attempt_capture", b.AttemptID, "w", androidAttemptCapture{CaptureID: c.CaptureID, Ownership: r.Ownership}); err != nil {
		t.Fatal(err)
	}
}
