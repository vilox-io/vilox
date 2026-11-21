package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

// Only the native adapter is isolated here; HTTP native bytes are covered in
// providers/android. The API uses real bearer authentication, request journals,
// Netplane listener/route ownership, preparation records and SQLite commits.
type androidCaptureAPICall struct {
	Kind string
	Body any
}
type androidCaptureAPINative struct {
	mu       sync.Mutex
	calls    []androidCaptureAPICall
	result   contracts.NativeNetworkCaptureResult
	frames   []contracts.NativeNetworkCaptureEvent
	lostStop bool
	gap      bool
}

func androidCaptureAPINativeNew() *androidCaptureAPINative {
	n := &androidCaptureAPINative{}
	for i, raw := range []string{`{"kind":"vpn_started", "detail":"原始 UTF-8"}`, `{ "kind": "tun_closed" }`, `{"kind":"producers_retired"}`} {
		n.frames = append(n.frames, contracts.NativeNetworkCaptureEvent{Sequence: strconv.Itoa(i + 1), EventJson: raw, Sha256: digest.Hash([]byte(raw))})
	}
	return n
}
func (n *androidCaptureAPINative) NetworkCapturePrepare(_ context.Context, _ contracts.Device, q contracts.NativeNetworkCapturePrepareRequest) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, androidCaptureAPICall{"prepare", q})
	n.result = contracts.NativeNetworkCaptureResult{ProtocolVersion: q.ProtocolVersion, DeviceID: q.Owner.DeviceID, PreparationID: q.Owner.PreparationID, NetworkSessionID: q.Owner.NetworkSessionID, RouteID: q.Owner.RouteID, CaptureID: q.Owner.CaptureID, Generation: q.Owner.Generation, State: "consent_required", PlanHash: strings.Repeat("a", 64), EventHighWatermark: "0", ProxyAddress: q.ProxyAddress, DnsAddress: q.DnsAddress, UnderlyingNetworkHandle: q.UnderlyingNetworkHandle, ActualApps: []contracts.NativeNetworkCaptureApp{}, Operation: contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "prepare", State: "completed"}, Platform: "android", Permission: "required", SystemConsent: &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "pending"}}
	for i, app := range q.AppIDs {
		uid := int64(10100 + i)
		n.result.ActualApps = append(n.result.ActualApps, contracts.NativeNetworkCaptureApp{AppID: app, Uid: &uid})
	}
	return n.result, nil
}
func (n *androidCaptureAPINative) mutation(q contracts.NativeNetworkCaptureMutationRequest, kind string) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, androidCaptureAPICall{kind, q})
	n.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: kind, State: "completed"}
	n.result.State = "prepared"
	n.result.Permission = "granted"
	n.result.SystemConsent = &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "granted"}
	if kind == "start" {
		n.result.State, n.result.EventHighWatermark = "active", "1"
		n.result.AppScopeApplied = true
	}
	return n.result, nil
}
func (n *androidCaptureAPINative) NetworkCaptureConsent(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutation(q, "consent")
}
func (n *androidCaptureAPINative) NetworkCaptureStart(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutation(q, "start")
}
func (n *androidCaptureAPINative) NetworkCaptureStop(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStopRequest) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, androidCaptureAPICall{"stop", q})
	n.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "stop", State: "completed"}
	n.result.State, n.result.TunClosed, n.result.ProducersRetired, n.result.EventHighWatermark = "closed", true, true, "3"
	if n.lostStop {
		n.lostStop = false
		return contracts.NativeNetworkCaptureResult{}, &providers.TransportError{Written: true, Cause: io.ErrUnexpectedEOF}
	}
	return n.result, nil
}
func (n *androidCaptureAPINative) NetworkCaptureStatus(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, androidCaptureAPICall{"status", q})
	return n.result, nil
}
func (n *androidCaptureAPINative) NetworkCaptureEvents(_ context.Context, _ contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, androidCaptureAPICall{"events", q})
	after, _ := strconv.Atoi(q.After)
	high, _ := strconv.Atoi(n.result.EventHighWatermark)
	end := min(high, after+int(q.Limit))
	page := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, EventHighWatermark: n.result.EventHighWatermark, Events: append([]contracts.NativeNetworkCaptureEvent{}, n.frames[after:end]...), NextAfter: strconv.Itoa(end)}
	if n.gap && len(page.Events) > 1 {
		page.Events = page.Events[1:]
	}
	return page, nil
}
func (n *androidCaptureAPINative) recorded() []androidCaptureAPICall {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]androidCaptureAPICall{}, n.calls...)
}
func (n *androidCaptureAPINative) count(kind string) int {
	total := 0
	for _, call := range n.recorded() {
		if call.Kind == kind {
			total++
		}
	}
	return total
}

type androidCaptureAPIRoute struct{ iosPreparationAPIRoute }

func (androidCaptureAPIRoute) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return map[int]bool{}, nil
}

type androidCaptureAPIFixture struct {
	s       *Server
	token   string
	session netplane.Session
	device  contracts.Device
	native  *androidCaptureAPINative
}

func androidCaptureAPISetup(t *testing.T) androidCaptureAPIFixture {
	t.Helper()
	s, token := testAPI(t)
	native := androidCaptureAPINativeNew()
	device := contracts.Device{DeviceID: "api-android-device", Platform: "android", Kind: "physical", PreparationID: "api-preparation", PlatformIdentityRef: "android:api-fixture", DebugTarget: "api-fixture-carrier", BootIdentity: "api-fixture-boot", ConnectionGeneration: "api-fixture-connection", SessionID: "native-ui", Epoch: "native-epoch", Presence: contracts.DevicePresence{Status: "present"}}
	ws := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.fixture.app"}, AllowedApps: map[string][]string{"android": {"dev.fixture.second"}}}
	preparation := contracts.PreparationRecord{PreparationID: device.PreparationID, WorkspaceID: "w", DeviceID: device.DeviceID, Kind: "native", State: "completed", CandidateDevice: device}
	if err := s.Store.Batch(t.Context(), []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: ws}, {Kind: "device", ID: device.DeviceID, Value: device}, {Kind: "preparation", ID: preparation.PreparationID, Workspace: "w", Value: preparation}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	s.Net.Routes = proxyroute.New(s.Store, map[string]proxyroute.Adapter{"android": androidCaptureAPIRoute{}}, "api-capture-engine", s.Net.ClaimProxyRoute, s.Net.VerifyProxyListener)
	t.Cleanup(func() {
		native.mu.Lock()
		native.gap, native.lostStop = false, false
		native.mu.Unlock()
		if err := s.Net.Close(); err != nil {
			t.Error(err)
		}
	})
	session, err := s.Net.Open(t.Context(), netplane.Session{WorkspaceID: "w", DeviceID: device.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "desktop"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Net.PrepareProxyRoute(t.Context(), "w", session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 19380}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.GetInWorkspace(t.Context(), "network_session", session.SessionID, "w", &session); err != nil {
		t.Fatal(err)
	}
	if err = s.Net.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: native, EngineInstance: "api-capture-engine"}); err != nil {
		t.Fatal(err)
	}
	return androidCaptureAPIFixture{s: s, token: token, session: session, device: device, native: native}
}
func androidCaptureAPISuccess(t *testing.T, f androidCaptureAPIFixture, method, id string, params map[string]any, target any) {
	t.Helper()
	status, response := request(t, f.s, f.token, method, "w", id, params)
	if status != 200 || response.Error.Code != "" {
		t.Fatalf("%s HTTP %d business error %+v", method, status, response.Error)
	}
	if target != nil {
		body, err := json.Marshal(response.Result)
		if err != nil {
			t.Fatal(err)
		}
		shape := "AndroidNetworkCapture"
		if method == "network.androidCapture.events" {
			shape = "NativeNetworkCaptureEventsResult"
		}
		if method != "request.status" {
			if err := contracts.Validate(shape, json.RawMessage(body)); err != nil {
				t.Fatal("noncanonical RPC result", err)
			}
		}
		if err := json.Unmarshal(body, target); err != nil {
			t.Fatal(err)
		}
	}
}
func androidCaptureAPIError(t *testing.T, f androidCaptureAPIFixture, token, method, workspace, id, code string, httpStatus int, params map[string]any) contracts.APIResponse {
	t.Helper()
	status, response := request(t, f.s, token, method, workspace, id, params)
	if status != httpStatus || response.Error.Code != code {
		t.Fatalf("%s want HTTP %d %s; got HTTP %d %+v", method, httpStatus, code, status, response.Error)
	}
	return response
}
func androidCaptureAPIPrepare(t *testing.T, f androidCaptureAPIFixture) contracts.AndroidNetworkCapture {
	t.Helper()
	var result contracts.AndroidNetworkCapture
	id := client.RequestID()
	androidCaptureAPISuccess(t, f, "network.androidCapture.prepare", id, map[string]any{"sessionId": f.session.SessionID, "appIds": []string{"dev.fixture.second", "dev.fixture.app"}, "dnsAddress": "192.0.2.53:53", "underlyingNetworkHandle": "12345"}, &result)
	if result.PrepareRequestID != id || result.NativeResult.Operation.RequestID != id {
		t.Fatal("prepare identity was replaced", result)
	}
	return result
}
func androidCaptureAPIRunning(t *testing.T, f androidCaptureAPIFixture) contracts.AndroidNetworkCapture {
	t.Helper()
	result := androidCaptureAPIPrepare(t, f)
	for _, kind := range []string{"consent", "start"} {
		id := client.RequestID()
		androidCaptureAPISuccess(t, f, "network.androidCapture."+kind, id, map[string]any{"captureId": result.CaptureID}, &result)
		if result.NativeResult.Operation.RequestID != id || result.NativeResult.Operation.Kind != kind {
			t.Fatal("mutation identity was replaced", result)
		}
	}
	return result
}
func androidCaptureAPISaved(t *testing.T, f androidCaptureAPIFixture, id string) contracts.AndroidNetworkCapture {
	t.Helper()
	var stored struct {
		Capture contracts.AndroidNetworkCapture `json:"capture"`
	}
	if _, err := f.s.Store.GetInWorkspace(t.Context(), "android_capture", id, "w", &stored); err != nil {
		t.Fatal(err)
	}
	return stored.Capture
}

func TestAndroidCaptureRPCExactMutationIDsStatusOriginalEventsAndZeroStop(t *testing.T) {
	f := androidCaptureAPISetup(t)
	c := androidCaptureAPIRunning(t, f)
	if c.State != "running" || c.EventAfter != "1" || c.Owner.DeviceID != f.device.DeviceID || c.Owner.PreparationID != f.device.PreparationID || c.Owner.NetworkSessionID != f.session.SessionID || c.Owner.RouteID != f.session.RouteID || c.Owner.CaptureID != c.CaptureID || c.Owner.Generation == "" || c.PrincipalID != "desktop" || c.BindingID != f.session.BindingID {
		t.Fatal("RPC did not pin actual manual capture ownership", c)
	}
	startID := c.NativeResult.Operation.RequestID
	outerStatusID := client.RequestID()
	androidCaptureAPISuccess(t, f, "network.androidCapture.status", outerStatusID, map[string]any{"captureId": c.CaptureID, "originalRequestId": startID}, &c)
	var page contracts.NativeNetworkCaptureEventsResult
	eventID := client.RequestID()
	androidCaptureAPISuccess(t, f, "network.androidCapture.events", eventID, map[string]any{"captureId": c.CaptureID, "limit": 7}, &page)
	if page.NextAfter != "1" || len(page.Events) != 0 {
		t.Fatal("event read changed already committed cursor", page)
	}
	var eventRequest map[string]any
	androidCaptureAPISuccess(t, f, "request.status", "", map[string]any{"method": "network.androidCapture.events", "requestId": eventID}, &eventRequest)
	if eventRequest["status"] != "complete" {
		t.Fatal("events mutation did not retain original RPC identity", eventRequest)
	}
	stopID := client.RequestID()
	androidCaptureAPISuccess(t, f, "network.androidCapture.stop", stopID, map[string]any{"captureId": c.CaptureID, "timeoutMs": 0}, &c)
	if c.State != "closed" || c.ProofRef == "" || c.StopIntent.RequestID != stopID || c.StopIntent.TimeoutMs != 0 || c.EventAfter != "3" || c.EventHigh != "3" || !c.NativeResult.TunClosed || !c.NativeResult.ProducersRetired {
		t.Fatal("zero budget or final closure fact lost", c)
	}
	sawExplicitEvents := false
	for _, call := range f.native.recorded() {
		switch q := call.Body.(type) {
		case contracts.NativeNetworkCapturePrepareRequest:
			if q.RequestID != c.PrepareRequestID || q.Owner != c.Owner || !reflect.DeepEqual(q.AppIDs, []string{"dev.fixture.app", "dev.fixture.second"}) || q.ProxyAddress != "127.0.0.1:19380" || q.DnsAddress != "192.0.2.53:53" || q.UnderlyingNetworkHandle != "12345" {
				t.Fatal(q)
			}
		case contracts.NativeNetworkCaptureMutationRequest:
			if q.Owner != c.Owner || q.PlanHash != c.NativeResult.PlanHash || q.RequestID == "" {
				t.Fatal(q)
			}
		case contracts.NativeNetworkCaptureStopRequest:
			if q.RequestID != stopID || q.TimeoutMs != 0 || q.Owner != c.Owner || q.PlanHash != c.NativeResult.PlanHash {
				t.Fatal("stop substituted ID/budget", q)
			}
		case contracts.NativeNetworkCaptureStatusRequest:
			if q.RequestID != startID || q.RequestID == outerStatusID || q.Owner != c.Owner {
				t.Fatal("outer status ID replaced original operation", q)
			}
		case contracts.NativeNetworkCaptureEventsRequest:
			if q.Owner != c.Owner {
				t.Fatal(q)
			}
			if q.Limit == 7 && q.After == "1" {
				sawExplicitEvents = true
			}
		}
	}
	if !sawExplicitEvents || f.native.count("prepare") != 1 || f.native.count("consent") != 1 || f.native.count("start") != 1 || f.native.count("stop") != 1 || f.native.count("status") != 1 {
		t.Fatal("RPC limit was replaced or mutation was dispatched again", f.native.recorded())
	}
	for _, frame := range f.native.frames {
		var saved contracts.NativeNetworkCaptureEvent
		if _, err := f.s.Store.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":"+frame.Sequence, "w", &saved); err != nil || saved != frame {
			t.Fatal("native bytes changed at API/service boundary", saved, err)
		}
	}
	var closure contracts.ResourceClosure
	if _, err := f.s.Store.GetInWorkspace(t.Context(), "closure", c.ResourceID, "w", &closure); err != nil || closure.Status != "closed" || closure.ProofRef != c.ProofRef {
		t.Fatal(closure, err)
	}
	t.Logf("four exact RPC mutation IDs; original status ID retained; zero Stop; immutable event cursor %s and durable closure %s", c.EventAfter, c.ProofRef)
}

func TestAndroidCaptureRPCLostStopAndEventGapKeepOriginalIntentWithoutReplay(t *testing.T) {
	f := androidCaptureAPISetup(t)
	c := androidCaptureAPIRunning(t, f)
	f.native.mu.Lock()
	f.native.lostStop = true
	f.native.mu.Unlock()
	stopID := client.RequestID()
	params := map[string]any{"captureId": c.CaptureID, "timeoutMs": 0}
	lost := androidCaptureAPIError(t, f, f.token, "network.androidCapture.stop", "w", stopID, "ANDROID_CAPTURE_UNCONFIRMED", 200, params)
	if lost.Result != nil {
		t.Fatal("HTTP 200 was presented as business success", lost)
	}
	var receipt map[string]any
	androidCaptureAPISuccess(t, f, "request.status", "", map[string]any{"method": "network.androidCapture.stop", "requestId": stopID}, &receipt)
	storedResult, ok := receipt["result"].(map[string]any)
	storedError, hasError := storedResult["error"].(map[string]any)
	if !ok || !hasError || receipt["status"] != "complete" || storedError["code"] != "ANDROID_CAPTURE_UNCONFIRMED" {
		t.Fatal("original error receipt was replaced", receipt)
	}
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.stop", "w", stopID, "ANDROID_CAPTURE_UNCONFIRMED", 200, params)
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.stop", "w", client.RequestID(), "ANDROID_CAPTURE_STOP_ALREADY_ADMITTED", 200, params)
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.status", "w", client.RequestID(), "ANDROID_CAPTURE_ORIGINAL_REQUEST_REQUIRED", 200, map[string]any{"captureId": c.CaptureID, "originalRequestId": "invented-original"})
	if f.native.count("stop") != 1 || f.native.count("status") != 0 {
		t.Fatal("lost mutation was resent or status identity substituted", f.native.recorded())
	}
	f.native.mu.Lock()
	f.native.gap = true
	f.native.mu.Unlock()
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.status", "w", client.RequestID(), "ANDROID_CAPTURE_UNCONFIRMED", 200, map[string]any{"captureId": c.CaptureID, "originalRequestId": stopID})
	saved := androidCaptureAPISaved(t, f, c.CaptureID)
	var closure contracts.ResourceClosure
	if _, err := f.s.Store.GetInWorkspace(t.Context(), "closure", saved.ResourceID, "w", &closure); err != nil || closure.Status == "closed" || saved.State == "closed" || saved.ProofRef != "" || saved.EventAfter != "1" || saved.EventHigh != "3" || saved.StopIntent.RequestID != stopID {
		t.Fatal("gap released original owner", saved, closure, err)
	}
	var absent contracts.NativeNetworkCaptureEvent
	if _, err := f.s.Store.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":2", "w", &absent); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("gapped page partially committed", err)
	}
	f.native.mu.Lock()
	f.native.gap = false
	f.native.mu.Unlock()
	for _, sequence := range []string{"2", "3"} {
		var page contracts.NativeNetworkCaptureEventsResult
		androidCaptureAPISuccess(t, f, "network.androidCapture.events", client.RequestID(), map[string]any{"captureId": c.CaptureID, "limit": 1}, &page)
		if page.NextAfter != sequence || len(page.Events) != 1 || page.Events[0].Sequence != sequence {
			t.Fatal(page)
		}
	}
	androidCaptureAPISuccess(t, f, "network.androidCapture.status", client.RequestID(), map[string]any{"captureId": c.CaptureID, "originalRequestId": stopID}, &c)
	if c.State != "closed" || c.ProofRef == "" || f.native.count("stop") != 1 || f.native.count("status") != 1 {
		t.Fatal("read-only reconciliation replayed Stop", c, f.native.recorded())
	}
	t.Log("lost Stop retained; false-success HTTP200 rejected; gap held cursor/owner; two exact event reads completed closure without replay")
}

func TestAndroidCaptureRPCRequiredBudgetsLimitAndOriginalIDRejectBeforeNative(t *testing.T) {
	f := androidCaptureAPISetup(t)
	c := androidCaptureAPIRunning(t, f)
	before := len(f.native.recorded())
	for _, test := range []struct {
		method string
		params map[string]any
	}{
		{"stop", map[string]any{"captureId": c.CaptureID}},
		{"stop", map[string]any{"captureId": c.CaptureID, "timeoutMs": -1}},
		{"events", map[string]any{"captureId": c.CaptureID}},
		{"events", map[string]any{"captureId": c.CaptureID, "limit": 0}},
		{"events", map[string]any{"captureId": c.CaptureID, "limit": 101}},
		{"status", map[string]any{"captureId": c.CaptureID}},
		{"status", map[string]any{"captureId": c.CaptureID, "originalRequestId": ""}},
	} {
		androidCaptureAPIError(t, f, f.token, "network.androidCapture."+test.method, "w", client.RequestID(), "INVALID_METHOD_PARAMETERS", 400, test.params)
	}
	if len(f.native.recorded()) != before {
		t.Fatal("invalid request acquired invented defaults", f.native.recorded())
	}
}

func TestAndroidCaptureRPCForeignPrincipalWorkspaceAndViewCannotStealCapture(t *testing.T) {
	f := androidCaptureAPISetup(t)
	c := androidCaptureAPIPrepare(t, f)
	foreign, err := f.s.Auth.Client(t.Context(), "foreign-cli", "cli", []string{"view", "network.manual"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.Store.Put(t.Context(), "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	before := len(f.native.recorded())
	for _, test := range []struct {
		method string
		params map[string]any
	}{
		{"status", map[string]any{"captureId": c.CaptureID, "originalRequestId": c.PrepareRequestID}},
		{"events", map[string]any{"captureId": c.CaptureID, "limit": 1}},
		{"stop", map[string]any{"captureId": c.CaptureID, "timeoutMs": 0}},
		{"consent", map[string]any{"captureId": c.CaptureID}},
		{"start", map[string]any{"captureId": c.CaptureID}},
	} {
		androidCaptureAPIError(t, f, foreign, "network.androidCapture."+test.method, "w", client.RequestID(), "ANDROID_CAPTURE_PRINCIPAL_MISMATCH", 200, test.params)
		androidCaptureAPIError(t, f, f.token, "network.androidCapture."+test.method, "other", client.RequestID(), "NOT_FOUND", 200, test.params)
	}
	androidCaptureAPIError(t, f, foreign, "network.androidCapture.prepare", "w", client.RequestID(), "ANDROID_CAPTURE_ACTIVE_OWNED_MANUAL_SESSION_REQUIRED", 200, map[string]any{"sessionId": f.session.SessionID, "appIds": []string{"dev.fixture.app"}, "dnsAddress": "192.0.2.53:53", "underlyingNetworkHandle": "12345"})
	androidCaptureAPIError(t, f, foreign, "request.status", "w", "", "NOT_FOUND", 200, map[string]any{"method": "network.androidCapture.prepare", "requestId": c.PrepareRequestID})
	if len(f.native.recorded()) != before {
		t.Fatal("foreign principal dispatched a native operation", f.native.recorded())
	}
	var principal authz.Principal
	if _, err = f.s.Store.Get(t.Context(), "principal", "desktop", &principal); err != nil {
		t.Fatal(err)
	}
	originalScopes := append([]string{}, principal.Scopes...)
	principal.Scopes = []string{"view"}
	if err = f.s.Store.Put(t.Context(), "principal", principal.ID, "", principal); err != nil {
		t.Fatal(err)
	}
	var viewed contracts.AndroidNetworkCapture
	androidCaptureAPISuccess(t, f, "network.androidCapture.status", client.RequestID(), map[string]any{"captureId": c.CaptureID, "originalRequestId": c.PrepareRequestID}, &viewed)
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.events", "w", client.RequestID(), "FORBIDDEN", 403, map[string]any{"captureId": c.CaptureID, "limit": 1})
	androidCaptureAPIError(t, f, f.token, "network.androidCapture.stop", "w", client.RequestID(), "FORBIDDEN", 403, map[string]any{"captureId": c.CaptureID, "timeoutMs": 0})
	principal.Scopes = originalScopes
	if err = f.s.Store.Put(t.Context(), "principal", principal.ID, "", principal); err != nil {
		t.Fatal(err)
	}
}
