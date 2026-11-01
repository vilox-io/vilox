package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type networkWaitFixture struct {
	t       *testing.T
	o       *Orchestrator
	w       contracts.Workspace
	a       contracts.Attempt
	origin  *httptest.Server
	client  *http.Client
	release func()
}

// Only this local origin gates the body; proxy capture and evidence are real.
func newNetworkWaitFixture(t *testing.T, strength string) *networkWaitFixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}
	if err = db.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() { n.Close() })
	s, err := n.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "observed", Action: "pass"}}})
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.URL.Path == "/incomplete" {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "short")
			return
		}
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		if r.URL.Path == "/open" {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, "second")
	}))
	t.Cleanup(origin.Close)
	proxy, err := url.Parse("http://" + s.Address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	// Release before closing the owned origin on every exit path.
	t.Cleanup(release)
	a := contracts.Attempt{AttemptID: "a", RunID: "r", BindingID: s.BindingID, DeviceID: "device", Lifecycle: "running", Checks: []contracts.CheckResult{{ObligationID: "hit", Required: true, Source: "network", SourceStrength: strength, Status: "not_run"}}}
	if err = db.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	return &networkWaitFixture{t: t, w: w, a: a, o: &Orchestrator{Store: db, Net: n, Evidence: ev, Authority: authority.New(db, ev, nil)}, origin: origin, client: &http.Client{Transport: transport, Timeout: 5 * time.Second}, release: release}
}
func (f *networkWaitFixture) request(path string) <-chan error {
	result := make(chan error, 1)
	go func() {
		r, err := f.client.Get(f.origin.URL + path)
		if err == nil {
			_, err = io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}
		result <- err
	}()
	return result
}
func (f *networkWaitFixture) flow(path, lifecycle string) contracts.Flow {
	f.t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		flows, err := f.o.Net.BindingFlows(context.Background(), "w", f.a.BindingID)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, flow := range flows {
			if strings.HasSuffix(flow.URL, path) && flow.RuleID == "observed" && flow.Lifecycle == lifecycle {
				return flow
			}
		}
		if time.Now().After(end) {
			f.t.Fatal("actual proxy did not publish expected flow", path, lifecycle, flows)
		}
		time.Sleep(time.Millisecond)
	}
}
func (f *networkWaitFixture) check(ctx context.Context, timeout int) (contracts.CheckResult, error) {
	return f.o.checkNetwork(ctx, f.w, f.a, map[string]any{"obligationId": "hit", "rule": "observed", "timeoutMs": timeout})
}
func (f *networkWaitFixture) assertFlow(check contracts.CheckResult, want contracts.Flow) contracts.Flow {
	f.t.Helper()
	if len(check.EvidenceRefs) == 0 {
		f.t.Fatal("matching flow evidence omitted", check)
	}
	data, _, release, err := f.o.Evidence.ReadOwned(context.Background(), check.EvidenceRefs[0], "w")
	if err != nil {
		f.t.Fatal(err)
	}
	defer release()
	var got contracts.Flow
	if err = json.Unmarshal(data, &got); err != nil {
		f.t.Fatal(err)
	}
	if got.FlowID != want.FlowID || got.Lifecycle != want.Lifecycle || got.Incomplete != want.Incomplete || got.ExchangeRef != want.ExchangeRef {
		f.t.Fatal("check selected another stage or flow", got, want)
	}
	if refs := networkCheckEvidenceRefs(check.EvidenceRefs[0], got); !reflect.DeepEqual(check.EvidenceRefs, refs) {
		f.t.Fatal("payload roots omitted", check.EvidenceRefs, refs)
	}
	for _, id := range check.EvidenceRefs {
		if _, err = f.o.Evidence.Verify(context.Background(), id, "w"); err != nil {
			f.t.Fatal(id, err)
		}
	}
	return got
}
func TestNetworkWaitCompletesActualBodyBeforePassing(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	request := f.request("/open")
	f.flow("/open", "open")
	type result struct {
		check contracts.CheckResult
		err   error
	}
	done := make(chan result, 1)
	go func() { c, e := f.check(context.Background(), 2000); done <- result{c, e} }()
	select {
	case r := <-done:
		t.Fatal("open checkpoint settled before response completion", r)
	case <-time.After(150 * time.Millisecond):
	}
	f.release()
	if err := <-request; err != nil {
		t.Fatal(err)
	}
	closed := f.flow("/open", "closed")
	select {
	case r := <-done:
		if r.err != nil || r.check.Status != "pass" {
			t.Fatal(r)
		}
		f.assertFlow(r.check, closed)
	case <-time.After(3 * time.Second):
		t.Fatal("completed response not observed")
	}
}
func TestNetworkWaitEarlierOpenDoesNotHideCompletedMatch(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	f.request("/open")
	f.flow("/open", "open")
	if err := <-f.request("/closed"); err != nil {
		t.Fatal(err)
	}
	closed := f.flow("/closed", "closed")
	flows, err := f.o.Net.BindingFlows(context.Background(), "w", f.a.BindingID)
	if err != nil || len(flows) != 2 || flows[0].Lifecycle != "open" {
		t.Fatal("fixture did not exercise earlier open match", flows, err)
	}
	c, err := f.check(context.Background(), 1000)
	if err != nil || c.Status != "pass" {
		t.Fatal(c, err)
	}
	f.assertFlow(c, closed)
}
func TestNetworkWaitPrefersCompleteRequiredSourceStrength(t *testing.T) {
	f := newNetworkWaitFixture(t, "target-app")
	if err := <-f.request("/weak"); err != nil {
		t.Fatal(err)
	}
	f.flow("/weak", "closed")
	if err := <-f.request("/strong"); err != nil {
		t.Fatal(err)
	}
	strong := f.flow("/strong", "closed")
	// This isolated metadata fixture tests selection, not real app attribution.
	strong.AppIdentity = "verified"
	if err := f.o.Store.Put(context.Background(), "flow", strong.FlowID, "w", strong); err != nil {
		t.Fatal(err)
	}
	c, err := f.check(context.Background(), 1000)
	if err != nil || c.Status != "pass" || c.SourceStrength != "target-app" {
		t.Fatal(c, err)
	}
	f.assertFlow(c, strong)
}
func TestNetworkWaitTerminalIncompleteRemainsUnverified(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	if err := <-f.request("/incomplete"); err == nil {
		t.Fatal("truncated origin unexpectedly completed")
	}
	flow := f.flow("/incomplete", "closed")
	if !flow.Incomplete {
		t.Fatal("proxy lost incomplete response", flow)
	}
	c, err := f.check(context.Background(), 1000)
	if err != nil || c.Status != "unverified" {
		t.Fatal(c, err)
	}
	f.assertFlow(c, flow)
}
func TestNetworkWaitOpenTimeoutRetainsActualFlowEvidence(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	requestCtx, cancelRequest := context.WithCancel(t.Context())
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, f.origin.URL+"/open", nil)
	if err != nil {
		t.Fatal(err)
	}
	requestDone := make(chan error, 1)
	go func() {
		response, err := f.client.Do(request)
		if err == nil {
			_, err = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		requestDone <- err
	}()
	defer func() {
		cancelRequest()
		if err := <-requestDone; !errors.Is(err, context.Canceled) {
			t.Error("gated producer did not retire through cancellation", err)
		}
	}()
	// "open" includes both request admission and the later response-header
	// checkpoint. Wait for that exact durable stage while the body stays gated.
	ready, cancelReady := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelReady()
	var open contracts.Flow
	for open.FlowID == "" {
		wake := f.o.Store.Wake()
		flows, err := f.o.Net.BindingFlows(ready, "w", f.a.BindingID)
		if err != nil {
			t.Fatal(err)
		}
		for _, flow := range flows {
			if strings.HasSuffix(flow.URL, "/open") && flow.RuleID == "observed" && flow.Lifecycle == "open" && flow.Status == http.StatusOK && flow.ResponseContentType == "application/octet-stream" {
				open = flow
				break
			}
		}
		if open.FlowID != "" {
			break
		}
		select {
		case <-wake:
		case <-ready.Done():
			t.Fatal("proxy did not commit the open response-header checkpoint", ready.Err())
		}
	}
	start := time.Now()
	c, err := f.check(context.Background(), 180)
	if err != nil || c.Status != "unverified" || !strings.Contains(c.Message, "did not complete") {
		t.Fatal(c, err)
	}
	elapsed := time.Since(start)
	if elapsed < 180*time.Millisecond || elapsed > time.Second {
		t.Fatal("original deadline reset or ignored", elapsed)
	}
	captured := f.assertFlow(c, open)
	if captured.Lifecycle != "open" || !captured.Incomplete || captured.Status != http.StatusOK || !reflect.DeepEqual(captured.ResponseHeaders, open.ResponseHeaders) {
		t.Fatal("timeout evidence did not retain the open flow", captured)
	}
	data, item, release, err := f.o.Evidence.ReadOwned(t.Context(), captured.ExchangeRef, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var exchange contracts.NetworkExchange
	if err := contracts.DecodeJSON(data, &exchange); err != nil {
		t.Fatal(err)
	}
	if item.Kind != "network_exchange" || exchange.FlowID != captured.FlowID || exchange.Response.Status != captured.Status || http.Header(exchange.Response.Headers).Get("Content-Type") != captured.ResponseContentType {
		t.Fatal("check's immutable exchange does not describe its captured stage", item, exchange, captured)
	}
}
func TestNetworkWaitCancellationDoesNotRecordOrDispatch(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	f.request("/open")
	f.flow("/open", "open")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.check(ctx, 2000); done <- err }()
	select {
	case err := <-done:
		t.Fatal("open flow returned before cancellation", err)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not end observation wait")
	}
	var a contracts.Attempt
	if _, err := f.o.Store.Get(context.Background(), "attempt", "a", &a); err != nil {
		t.Fatal(err)
	}
	if a.Checks[0].Status != "not_run" || len(a.EvidenceRefs) != 0 {
		t.Fatal("canceled observation recorded a check", a)
	}
	inputs, err := f.o.Authority.Inputs(context.Background(), "r")
	if err != nil || len(inputs) != 0 {
		t.Fatal("observation dispatched native input", inputs, err)
	}
}
func TestNetworkWaitWithoutAnyMatchStillFailsAtDeadline(t *testing.T) {
	f := newNetworkWaitFixture(t, "route-only")
	c, err := f.check(context.Background(), 20)
	if err != nil || c.Status != "fail" || len(c.EvidenceRefs) != 0 || !strings.Contains(c.Message, "rule not observed") {
		t.Fatal(c, err)
	}
}
