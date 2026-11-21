package android

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func captureDevice() contracts.Device {
	return contracts.Device{DeviceID: "device", PreparationID: "preparation", SessionID: "ui-session", Platform: "android"}
}
func capturePrepare() contracts.NativeNetworkCapturePrepareRequest {
	return contracts.NativeNetworkCapturePrepareRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: contracts.NativeNetworkCaptureOwner{DeviceID: "device", PreparationID: "preparation", NetworkSessionID: "network-session", RouteID: "route", CaptureID: "capture", Generation: "generation"}, RequestID: "prepare-request", AppIDs: []string{"dev.fixture.second", "dev.fixture.first"}, ProxyAddress: "192.0.2.1:8080", DnsAddress: "[2001:db8::1]:5353", UnderlyingNetworkHandle: "123456789"}
}
func captureFrozen() providers.NetworkCapturePlan {
	q := capturePrepare()
	firstUID, secondUID := int64(10001), int64(10002)
	return providers.NetworkCapturePlan{Owner: q.Owner, AppIDs: q.AppIDs, PlanHash: strings.Repeat("a", 64), ActualApps: []contracts.NativeNetworkCaptureApp{{AppID: "dev.fixture.first", Uid: &firstUID}, {AppID: "dev.fixture.second", Uid: &secondUID}}, ProxyAddress: q.ProxyAddress, DNSAddress: q.DnsAddress, UnderlyingNetworkHandle: q.UnderlyingNetworkHandle}
}
func captureReceipt(kind, id string) contracts.NativeNetworkCaptureResult {
	p := captureFrozen()
	r := contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: p.Owner.DeviceID, PreparationID: p.Owner.PreparationID, NetworkSessionID: p.Owner.NetworkSessionID, RouteID: p.Owner.RouteID, CaptureID: p.Owner.CaptureID, Generation: p.Owner.Generation, State: "active", PlanHash: p.PlanHash, ActualApps: append([]contracts.NativeNetworkCaptureApp{}, p.ActualApps...), ProxyAddress: p.ProxyAddress, DnsAddress: p.DNSAddress, UnderlyingNetworkHandle: p.UnderlyingNetworkHandle, EventHighWatermark: "0", Platform: "android", Permission: "granted", AppScopeApplied: true}
	if kind != "" {
		r.Operation = contracts.NativeNetworkCaptureOperation{RequestID: id, Kind: kind, State: "completed"}
	}
	return r
}
func captureTestProvider(t *testing.T, handler http.HandlerFunc) (*Provider, *providers.Agent) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry()
	if err := registry.Bind(captureDevice(), agent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := agent.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	// Any accidental platform command would fail. Capture only uses the
	// Registry's existing device/preparation native carrier.
	return New("must-not-execute-adb-for-network-capture", registry), agent
}
func captureWrite(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}
func captureDecode(t *testing.T, r *http.Request, value any) {
	t.Helper()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		t.Error(err)
	}
}

type captureRoundTrip func(*http.Request) (*http.Response, error)

func (f captureRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNetworkCapturePreparedCarrierExplicitLifecyclePreservesRequestAndBudget(t *testing.T) {
	q, frozen := capturePrepare(), captureFrozen()
	var mu sync.Mutex
	paths := []string{}
	provider, agent := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/v2/network-capture/prepare":
			var got contracts.NativeNetworkCapturePrepareRequest
			captureDecode(t, r, &got)
			if !reflect.DeepEqual(got, q) {
				t.Error("prepare bytes altered", got)
			}
			result := captureReceipt("prepare", q.RequestID)
			result.State, result.Permission, result.AppScopeApplied = "consent_required", "required", false
			result.SystemConsent = &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "pending"}
			captureWrite(t, w, result)
		case "/v2/network-capture/consent", "/v2/network-capture/start":
			var got contracts.NativeNetworkCaptureMutationRequest
			captureDecode(t, r, &got)
			kind := strings.TrimPrefix(r.URL.Path, "/v2/network-capture/")
			if got.Owner != q.Owner || got.PlanHash != frozen.PlanHash || got.RequestID != kind+"-request" {
				t.Error(got)
			}
			captureWrite(t, w, captureReceipt(kind, got.RequestID))
		case "/v2/network-capture/status":
			var got contracts.NativeNetworkCaptureStatusRequest
			captureDecode(t, r, &got)
			if got.Owner != q.Owner || got.RequestID != "start-request" {
				t.Error(got)
			}
			captureWrite(t, w, captureReceipt("start", got.RequestID))
		case "/v2/network-capture/stop":
			var got contracts.NativeNetworkCaptureStopRequest
			captureDecode(t, r, &got)
			// The Engine has already frozen this relative native budget. The
			// caller's earlier deadline may abort the receipt, never rewrite it.
			if got.TimeoutMs != 60000 || got.RequestID != "stop-request" || got.Owner != q.Owner || got.PlanHash != frozen.PlanHash {
				t.Error("stop request changed", got)
			}
			result := captureReceipt("stop", got.RequestID)
			result.State, result.TunClosed, result.ProducersRetired = "closed", true, true
			captureWrite(t, w, result)
		default:
			t.Error("unexpected autonomous call", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	transport := agent.Control.Transport
	agent.Control.Transport = captureRoundTrip(func(r *http.Request) (*http.Response, error) {
		got, ok := r.Context().Deadline()
		if !ok || !got.Equal(deadline) {
			t.Error("capture acquired an implicit transport deadline", got, deadline)
		}
		return transport.RoundTrip(r)
	})
	result, err := provider.NetworkCapturePrepare(ctx, captureDevice(), q)
	if err != nil || result.SystemConsent == nil || result.SystemConsent.State != "pending" || result.State != "consent_required" {
		t.Fatal(result, err)
	}
	mutation := contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, PlanHash: result.PlanHash, RequestID: "consent-request"}
	if _, err = provider.NetworkCaptureConsent(ctx, captureDevice(), frozen, mutation); err != nil {
		t.Fatal(err)
	}
	mutation.RequestID = "start-request"
	if _, err = provider.NetworkCaptureStart(ctx, captureDevice(), frozen, mutation); err != nil {
		t.Fatal(err)
	}
	// A UI execution session may change while the independently owned capture
	// remains selected by device/preparation/network/route/capture/generation.
	device := captureDevice()
	device.SessionID = "different-ui-session"
	if _, err = provider.NetworkCaptureStatus(ctx, device, frozen, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, RequestID: mutation.RequestID}); err != nil {
		t.Fatal(err)
	}
	result, err = provider.NetworkCaptureStop(ctx, device, frozen, contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, PlanHash: frozen.PlanHash, RequestID: "stop-request", TimeoutMs: 60000})
	if err != nil || !result.TunClosed || !result.ProducersRetired {
		t.Fatal(result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(paths, []string{"/v2/network-capture/prepare", "/v2/network-capture/consent", "/v2/network-capture/start", "/v2/network-capture/status", "/v2/network-capture/stop"}) {
		t.Fatal("capture performed undeclared operations", paths)
	}
}

func TestNetworkCaptureRejectsUnboundOwnerInvalidRequestAndMissingPreparationBeforeWrite(t *testing.T) {
	var calls atomic.Int64
	provider, agent := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	q := capturePrepare()
	for _, change := range []func(*contracts.NativeNetworkCapturePrepareRequest){
		func(q *contracts.NativeNetworkCapturePrepareRequest) { q.Owner.DeviceID = "foreign-device" },
		func(q *contracts.NativeNetworkCapturePrepareRequest) { q.Owner.PreparationID = "foreign-preparation" },
		func(q *contracts.NativeNetworkCapturePrepareRequest) { q.AppIDs = nil },
		func(q *contracts.NativeNetworkCapturePrepareRequest) {
			q.AppIDs = []string{"dev.fixture.first", "dev.fixture.first"}
		},
		func(q *contracts.NativeNetworkCapturePrepareRequest) { q.ProtocolVersion = "1.0.0" },
	} {
		request := q
		change(&request)
		_, err := provider.NetworkCapturePrepare(t.Context(), captureDevice(), request)
		captureNotWritten(t, err)
	}
	var result contracts.NativeNetworkCaptureResult
	// UID injection is forbidden even if an untyped internal caller reaches the
	// common carrier; only native PackageManager may resolve actual UIDs.
	body, _ := json.Marshal(q)
	var untyped map[string]any
	json.Unmarshal(body, &untyped)
	untyped["uid"] = 10001
	captureNotWritten(t, agent.Call(t.Context(), "network-capture/prepare", untyped, &result))
	badStop := contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, RequestID: "stop", PlanHash: captureFrozen().PlanHash, TimeoutMs: -1}
	_, err := provider.NetworkCaptureStop(t.Context(), captureDevice(), captureFrozen(), badStop)
	captureNotWritten(t, err)
	stopBytes, _ := json.Marshal(badStop)
	var missingTimeout map[string]any
	json.Unmarshal(stopBytes, &missingTimeout)
	delete(missingTimeout, "timeoutMs")
	captureNotWritten(t, agent.Call(t.Context(), "network-capture/stop", missingTimeout, &result))
	foreignPlan := captureFrozen()
	foreignPlan.Owner.Generation = "foreign-generation"
	_, err = provider.NetworkCaptureStart(t.Context(), captureDevice(), foreignPlan, contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, RequestID: "start", PlanHash: foreignPlan.PlanHash})
	captureNotWritten(t, err)
	if calls.Load() != 0 {
		t.Fatal("invalid request reached native", calls.Load())
	}
	missing := New("must-not-execute", providers.NewRegistry())
	_, err = missing.NetworkCapturePrepare(t.Context(), captureDevice(), q)
	captureNotWritten(t, err)
}

func captureNotWritten(t *testing.T, err error) {
	t.Helper()
	var transport *providers.TransportError
	if !errors.As(err, &transport) || transport.Written {
		t.Fatalf("expected exact before-write TransportError, got %T %v", err, err)
	}
}
func captureCode(t *testing.T, err error, code string) {
	t.Helper()
	var protocol *providers.ProtocolError
	if !errors.As(err, &protocol) || protocol.Code != code {
		t.Fatalf("want %s, got %T %v", code, err, err)
	}
}

func TestNetworkCaptureRejectsEveryForeignOwnerComponentAndPlanDrift(t *testing.T) {
	for _, component := range []string{"deviceId", "preparationId", "networkSessionId", "routeId", "captureId", "generation"} {
		t.Run(component, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := json.Marshal(captureReceipt("prepare", "prepare-request"))
				var value map[string]any
				json.Unmarshal(body, &value)
				value[component] = "foreign"
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCapturePrepare(t.Context(), captureDevice(), capturePrepare())
			captureCode(t, err, "NETWORK_CAPTURE_REPLY_OWNER_MISMATCH")
		})
	}
	for name, mutate := range map[string]func(*contracts.NativeNetworkCaptureResult){
		"hash":         func(r *contracts.NativeNetworkCaptureResult) { r.PlanHash = strings.Repeat("b", 64) },
		"uid":          func(r *contracts.NativeNetworkCaptureResult) { (*r.ActualApps[0].Uid)++ },
		"app":          func(r *contracts.NativeNetworkCaptureResult) { r.ActualApps[0].AppID = "dev.foreign.app" },
		"duplicate":    func(r *contracts.NativeNetworkCaptureResult) { r.ActualApps[1] = r.ActualApps[0] },
		"missing":      func(r *contracts.NativeNetworkCaptureResult) { r.ActualApps = r.ActualApps[:1] },
		"proxy":        func(r *contracts.NativeNetworkCaptureResult) { r.ProxyAddress = "192.0.2.2:8080" },
		"dns":          func(r *contracts.NativeNetworkCaptureResult) { r.DnsAddress = "192.0.2.2:53" },
		"handle":       func(r *contracts.NativeNetworkCaptureResult) { r.UnderlyingNetworkHandle = "999" },
		"missing-plan": func(r *contracts.NativeNetworkCaptureResult) { r.PlanHash = "" },
	} {
		t.Run(name, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				result := captureReceipt("start", "start-request")
				mutate(&result)
				captureWrite(t, w, result)
			})
			frozen := captureFrozen()
			_, err := provider.NetworkCaptureStart(t.Context(), captureDevice(), frozen, contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: frozen.Owner, RequestID: "start-request", PlanHash: frozen.PlanHash})
			captureCode(t, err, "NETWORK_CAPTURE_REPLY_PLAN_MISMATCH")
		})
	}
}

func TestNetworkCaptureValidatesNativeResponseShapeAndOperationIdentity(t *testing.T) {
	for _, field := range []string{"tunClosed", "permission", "platform", "appScopeApplied", "producersRetired", "deviceId", "actualApps"} {
		t.Run("missing-"+field, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := json.Marshal(captureReceipt("prepare", "prepare-request"))
				var value map[string]any
				json.Unmarshal(body, &value)
				delete(value, field)
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCapturePrepare(t.Context(), captureDevice(), capturePrepare())
			captureCode(t, err, "NATIVE_RESPONSE_SHAPE_INVALID")
		})
	}
	for name, operation := range map[string]contracts.NativeNetworkCaptureOperation{
		"missing-operation": {}, "foreign-request": {RequestID: "foreign", Kind: "prepare", State: "completed"}, "foreign-kind": {RequestID: "prepare-request", Kind: "start", State: "completed"},
	} {
		t.Run(name, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				value := captureReceipt("prepare", "prepare-request")
				value.Operation = operation
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCapturePrepare(t.Context(), captureDevice(), capturePrepare())
			captureCode(t, err, "NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
		})
	}
}

func TestNetworkCaptureLostStartReplyIsWrittenAndOnlyExplicitStatusReconcilesOriginalID(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/v2/network-capture/start" {
			var request contracts.NativeNetworkCaptureMutationRequest
			captureDecode(t, r, &request)
			if request.RequestID != "lost-start" || request.PlanHash != captureFrozen().PlanHash {
				t.Error(request)
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		var request contracts.NativeNetworkCaptureStatusRequest
		captureDecode(t, r, &request)
		if request.RequestID != "lost-start" {
			t.Error("status did not preserve original identity", request)
		}
		captureWrite(t, w, captureReceipt("start", request.RequestID))
	})
	frozen := captureFrozen()
	_, err := provider.NetworkCaptureStart(t.Context(), captureDevice(), frozen, contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: frozen.Owner, RequestID: "lost-start", PlanHash: frozen.PlanHash})
	var transport *providers.TransportError
	if !errors.As(err, &transport) || !transport.Written {
		t.Fatal("lost reply erased observed request bytes", err)
	}
	mu.Lock()
	if len(paths) != 1 {
		t.Fatal("adapter replayed or reconciled automatically", paths)
	}
	mu.Unlock()
	result, err := provider.NetworkCaptureStatus(t.Context(), captureDevice(), frozen, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: frozen.Owner, RequestID: "lost-start"})
	if err != nil || result.Operation.RequestID != "lost-start" || result.Operation.State != "completed" {
		t.Fatal(result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(paths, []string{"/v2/network-capture/start", "/v2/network-capture/status"}) {
		t.Fatal(paths)
	}
}

func TestNetworkCaptureCancellationAndDialFailurePreserveActualWrittenFact(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		<-release
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := provider.NetworkCapturePrepare(ctx, captureDevice(), capturePrepare()); done <- err }()
	<-started
	cancel()
	err := <-done
	close(release)
	var transport *providers.TransportError
	if !errors.As(err, &transport) || !transport.Written || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled written request lost uncertainty", err)
	}
	agent, err := providers.NewAgentWithDialer("http://127.0.0.1:1", func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("fixture dial refused")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(t.Context())
	var result contracts.NativeNetworkCaptureResult
	captureNotWritten(t, agent.Call(t.Context(), "network-capture/prepare", capturePrepare(), &result))
}

func TestNetworkCapturePartialReplyRemainsWrittenUnknown(t *testing.T) {
	var calls atomic.Int64
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 9999\r\n\r\n{\"protocolVersion\":")
		conn.Close()
	})
	_, err := provider.NetworkCapturePrepare(t.Context(), captureDevice(), capturePrepare())
	var transport *providers.TransportError
	if !errors.As(err, &transport) || !transport.Written || !errors.Is(err, io.ErrUnexpectedEOF) || calls.Load() != 1 {
		t.Fatal("partial reply fabricated outcome or replayed", err, calls.Load())
	}
}

func TestNetworkCaptureStopPreservesZeroAndLongBudgets(t *testing.T) {
	for _, budget := range []int64{0, 1<<63 - 1} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				var q contracts.NativeNetworkCaptureStopRequest
				captureDecode(t, r, &q)
				if q.TimeoutMs != budget {
					t.Error("native request budget rewritten", q.TimeoutMs, budget)
				}
				captureWrite(t, w, captureReceipt("stop", q.RequestID))
			})
			plan := captureFrozen()
			_, err := provider.NetworkCaptureStop(t.Context(), captureDevice(), plan, contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: plan.Owner, PlanHash: plan.PlanHash, RequestID: "stop-budget", TimeoutMs: budget})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNetworkCaptureStatusLostPrepareDiscoversOnlyFrozenRequestAndUnknownCannotClaimRetirement(t *testing.T) {
	for _, mode := range []string{"discovered", "unknown", "unknown-closed", "unknown-apps", "unknown-plan", "unknown-operation", "foreign-operation", "missing-operation"} {
		t.Run(mode, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				result := captureReceipt("prepare", "prepare-request")
				if strings.HasPrefix(mode, "unknown") {
					result = contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: "device", PreparationID: "preparation", NetworkSessionID: "network-session", RouteID: "route", CaptureID: "capture", Generation: "generation", State: "unknown", ActualApps: []contracts.NativeNetworkCaptureApp{}, EventHighWatermark: "0", Platform: "android", Permission: "unknown", AppScopeApplied: false}
				}
				switch mode {
				case "unknown-closed":
					result.TunClosed, result.ProducersRetired = true, true
				case "unknown-apps":
					result.ActualApps = captureFrozen().ActualApps
				case "unknown-plan":
					result.PlanHash = captureFrozen().PlanHash
				case "unknown-operation":
					result.Operation = captureReceipt("prepare", "prepare-request").Operation
				case "foreign-operation":
					result.Operation.RequestID = "foreign"
				case "missing-operation":
					result.Operation = contracts.NativeNetworkCaptureOperation{}
				}
				captureWrite(t, w, result)
			})
			plan := captureFrozen()
			plan.PlanHash, plan.ActualApps = "", nil
			result, err := provider.NetworkCaptureStatus(t.Context(), captureDevice(), plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: plan.Owner, RequestID: "prepare-request"})
			switch mode {
			case "discovered", "unknown":
				if err != nil {
					t.Fatal(result, err)
				}
			case "foreign-operation", "missing-operation":
				captureCode(t, err, "NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
			default:
				captureCode(t, err, "NETWORK_CAPTURE_UNKNOWN_FACTS_INVALID")
			}
		})
	}
}

func captureEvent(sequence, body string) contracts.NativeNetworkCaptureEvent {
	hash := sha256.Sum256([]byte(body))
	return contracts.NativeNetworkCaptureEvent{Sequence: sequence, EventJson: body, Sha256: hex.EncodeToString(hash[:])}
}
func TestNetworkCaptureEventPagesPreserveLargeExactNativeBytesAndCursor(t *testing.T) {
	// Greater than the platform-command 4 MiB inventory limit, while within the
	// native HTTP 8 MiB response budget. Hash exact UTF-8 bytes, not re-encoded JSON.
	large := `{"kind":"tcp","payload":"` + strings.Repeat("x", 5<<20) + `","unicode":"漢字","escaped":"\n"}`
	frames := []contracts.NativeNetworkCaptureEvent{captureEvent("1", large), captureEvent("2", `{"kind":"retired"}`)}
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var q contracts.NativeNetworkCaptureEventsRequest
		captureDecode(t, r, &q)
		index := 0
		if q.After == "1" {
			index = 1
		}
		captureWrite(t, w, contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, EventHighWatermark: "2", Events: []contracts.NativeNetworkCaptureEvent{frames[index]}, NextAfter: frames[index].Sequence})
	})
	request := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: captureFrozen().Owner, After: "0", Limit: 1}
	first, err := provider.NetworkCaptureEvents(t.Context(), captureDevice(), request)
	if err != nil || first.NextAfter != "1" || first.EventHighWatermark != "2" || len(first.Events) != 1 || first.Events[0] != frames[0] {
		t.Fatal("large native frame truncated or changed", err)
	}
	request.After = first.NextAfter
	second, err := provider.NetworkCaptureEvents(t.Context(), captureDevice(), request)
	if err != nil || len(second.Events) != 1 || second.Events[0] != frames[1] || second.NextAfter != "2" {
		t.Fatal(second, err)
	}
	t.Logf("verified exact native event bytes=%d SHA=%s across stable cursor 0→1→2", len(large), frames[0].Sha256)
}

func TestNetworkCaptureRejectsCorruptForeignGapAndFalseEmptyEventPages(t *testing.T) {
	for _, mode := range []string{"owner", "hash", "gap", "duplicate", "next", "high", "empty", "limit"} {
		t.Run(mode, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				result := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: captureFrozen().Owner, EventHighWatermark: "5", Events: []contracts.NativeNetworkCaptureEvent{captureEvent("4", `{"n":4}`), captureEvent("5", `{"n":5}`)}, NextAfter: "5"}
				switch mode {
				case "owner":
					result.Owner.Generation = "foreign"
				case "hash":
					result.Events[0].Sha256 = strings.Repeat("0", 64)
				case "gap":
					result.Events = result.Events[1:]
				case "duplicate":
					result.Events[1] = result.Events[0]
				case "next":
					result.NextAfter = "4"
				case "high":
					result.EventHighWatermark = "2"
				case "empty":
					result.Events, result.NextAfter = []contracts.NativeNetworkCaptureEvent{}, "3"
				case "limit":
					result.Events = append(result.Events, captureEvent("6", `{}`))
					result.EventHighWatermark, result.NextAfter = "6", "6"
				}
				captureWrite(t, w, result)
			})
			_, err := provider.NetworkCaptureEvents(t.Context(), captureDevice(), contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: captureFrozen().Owner, After: "3", Limit: 2})
			if err == nil {
				t.Fatal("accepted corrupt event page", mode)
			}
		})
	}
}

func TestNetworkCaptureOversizedEventResponseIsRejectedWithoutTruncation(t *testing.T) {
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		value := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: captureFrozen().Owner, EventHighWatermark: "1", Events: []contracts.NativeNetworkCaptureEvent{captureEvent("1", strings.Repeat("x", 8<<20))}, NextAfter: "1"}
		// The client intentionally abandons this over-budget response. A peer
		// write failure does not change the tested rejection into a server error.
		json.NewEncoder(w).Encode(value)
	})
	_, err := provider.NetworkCaptureEvents(t.Context(), captureDevice(), contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: captureFrozen().Owner, After: "0", Limit: 1})
	captureCode(t, err, "NATIVE_RESPONSE_TOO_LARGE")
}
