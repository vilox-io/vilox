package flowdecode

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"google.golang.org/protobuf/encoding/protowire"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type serviceFixture struct {
	db     *store.Store
	ev     *evidence.Store
	n      *netplane.Netplane
	s      *FlowStreamService
	plugin extensions.Installed
	p      authz.Principal
	ctx    context.Context
}

func serviceSetup(t *testing.T) *serviceFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	s := NewFlowStreamService(db, ev, n)
	f := &serviceFixture{db: db, ev: ev, n: n, s: s, p: authz.Principal{ID: "reader", Kind: "cli", Scopes: []string{"view"}, Workspaces: []string{"w"}}, ctx: ctx}
	t.Cleanup(func() { s.Close(context.Background()); n.Close(); ev.Close(context.Background()); db.Close() })
	engine, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(source, "vilox-bilibili"), "./internal/netplane/bilibili/cmd/vilox-bilibili")
	build.Dir = engine
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, name := range []string{"vilox-plugin.json", "flow.schema.json", "sdk.schema.json", "context.schema.json"} {
		raw, err := os.ReadFile(filepath.Join(engine, "..", "extensions", "bilibili", name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(source, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.plugin, err = (extensions.Manager{Root: db.Root}).Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func serviceWire(t *testing.T, path string) []byte {
	t.Helper()
	body := protowire.AppendString(protowire.AppendTag(nil, 2, protowire.BytesType), path)
	wire, err := netplane.EncodeUnary(body, "identity")
	if err != nil {
		t.Fatal(err)
	}
	return wire
}
func serviceQ(f *serviceFixture, flow string) StreamOpenRequest {
	return StreamOpenRequest{FlowID: flow, PluginID: f.plugin.ID, PluginVersion: f.plugin.Version, DecoderID: "flow-details"}
}
func serviceProxy(t *testing.T, f *serviceFixture) *http.Client {
	t.Helper()
	session, err := f.n.Open(f.ctx, netplane.Session{WorkspaceID: "w", DeviceID: "fixture", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	address, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(address)}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}
func serviceAwait(t *testing.T, f *serviceFixture, check func() bool) {
	t.Helper()
	for {
		wake := f.db.Wake()
		if check() {
			return
		}
		select {
		case <-f.ctx.Done():
			t.Fatal("fixture fact never published", f.ctx.Err())
		case <-wake:
		}
	}
}
func serviceFlow(t *testing.T, f *serviceFixture, key string) contracts.Flow {
	t.Helper()
	var found contracts.Flow
	serviceAwait(t, f, func() bool {
		rows, err := f.db.List(f.ctx, "flow", "w")
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			var flow contracts.Flow
			if err = json.Unmarshal(row, &flow); err != nil {
				t.Fatal(err)
			}
			for k, v := range flow.RequestHeaders {
				if strings.EqualFold(k, "X-Fixture") && v == key && flow.Status != 0 {
					found = flow
					return true
				}
			}
		}
		return false
	})
	return found
}
func serviceStored(t *testing.T, f *serviceFixture, id string) streamStored {
	t.Helper()
	var d streamStored
	if _, err := f.db.GetInWorkspace(f.ctx, "network_decode_stream", id, "w", &d); err != nil {
		t.Fatal(err)
	}
	return d
}
func serviceRecords(t *testing.T, f *serviceFixture, id string, done func(StreamPage, []StreamRecord) bool) (StreamPage, []StreamRecord) {
	t.Helper()
	cursor := ""
	all := []StreamRecord{}
	for {
		page, release, err := f.s.Read(f.ctx, "w", f.p, StreamReadRequest{SessionID: id, Cursor: cursor, Wait: true})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Records...)
		release()
		if done(page, all) {
			return page, all
		}
		if page.NextCursor != "" {
			cursor = page.NextCursor
		} else {
			cursor = page.ResumeCursor
		}
		if page.Session.State != "open" {
			t.Fatal("session ended before expected fact", page, all)
		}
	}
}
func recordsContain(records []StreamRecord, text string) bool {
	for _, r := range records {
		raw, _ := json.Marshal(r.Output)
		if strings.Contains(string(raw), text) {
			return true
		}
	}
	return false
}
func serviceClosed(t *testing.T, f *serviceFixture, id string) {
	t.Helper()
	var d streamStored
	serviceAwait(t, f, func() bool { d = serviceStored(t, f, id); return d.State != "open" })
	var c contracts.ResourceClosure
	if _, err := f.db.GetInWorkspace(f.ctx, "closure", d.ResourceID, "w", &c); err != nil {
		t.Fatal(err)
	}
	if d.State != "closed" || c.Status != "closed" || c.ProofRef == "" || d.ProcessOwner == nil || syscall.Kill(d.ProcessOwner.PID, 0) != syscall.ESRCH {
		t.Fatal("child retirement not proven", d, c)
	}
	t.Logf("session=%s pid=%d closed proof=%s", id, d.ProcessOwner.PID, c.ProofRef)
}
func serviceResponse(t *testing.T, f *serviceFixture, client *http.Client, origin, key string) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(f.ctx, "GET", origin+"/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Fixture", key)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response
}

func TestFlowStreamServiceInstalledBinaryRealProxyFirstFrameBeforeEOFParallelAndStablePages(t *testing.T) {
	f := serviceSetup(t)
	first := serviceWire(t, "/fixture/first")
	second := serviceWire(t, "/fixture/second")
	finishA, finishB := make(chan struct{}), make(chan struct{})
	var onceA, onceB sync.Once
	releaseA := func() { onceA.Do(func() { close(finishA) }) }
	releaseB := func() { onceB.Do(func() { close(finishB) }) }
	defer releaseA()
	defer releaseB()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc+proto")
		w.Header().Set("Trailer", "Grpc-Status")
		prefix, tail, finish := first, second, finishA
		if r.Header.Get("X-Fixture") == "b" {
			prefix, tail, finish = first[:3], first[3:], finishB
		}
		w.Write(prefix)
		w.(http.Flusher).Flush()
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		w.Write(tail)
		w.Header().Set("Grpc-Status", "0")
	}))
	t.Cleanup(origin.Close)
	client := serviceProxy(t, f)
	ra := serviceResponse(t, f, client, origin.URL, "a")
	rb := serviceResponse(t, f, client, origin.URL, "b")
	if _, err := io.ReadFull(ra.Body, make([]byte, len(first))); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(rb.Body, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	flowA, flowB := serviceFlow(t, f, "a"), serviceFlow(t, f, "b")
	a, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flowA.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flowB.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	pageA, recordsA := serviceRecords(t, f, a.SessionID, func(_ StreamPage, rs []StreamRecord) bool { return recordsContain(rs, "/fixture/first") })
	if pageA.Session.State != "open" || pageA.Session.Complete {
		t.Fatal("first frame required source EOF", pageA)
	}
	select {
	case <-finishA:
		t.Fatal("origin ended")
	default:
	}
	serviceRecords(t, f, b.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.Pending })
	old, release, err := f.s.Read(f.ctx, "w", f.p, StreamReadRequest{SessionID: a.SessionID, Limit: 1})
	if err != nil || old.NextCursor == "" {
		t.Fatal(old, err)
	}
	release()
	frozen, release, err := f.s.Read(f.ctx, "w", f.p, StreamReadRequest{SessionID: a.SessionID, Cursor: old.NextCursor, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	release()
	releaseA()
	if _, err := io.Copy(io.Discard, ra.Body); err != nil {
		t.Fatal(err)
	}
	releaseB()
	if _, err := io.Copy(io.Discard, rb.Body); err != nil {
		t.Fatal(err)
	}
	finalA, allA := serviceRecords(t, f, a.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	finalB, _ := serviceRecords(t, f, b.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	if !finalA.Session.Complete || !finalB.Session.Complete || !recordsContain(allA, "/fixture/second") {
		t.Fatal(finalA, finalB, allA)
	}
	again, release, err := f.s.Read(f.ctx, "w", f.p, StreamReadRequest{SessionID: a.SessionID, Cursor: old.NextCursor, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !reflect.DeepEqual(frozen.Records, again.Records) || frozen.HighWatermark != again.HighWatermark {
		t.Fatal("fixed page changed", frozen, again)
	}
	for _, r := range recordsA {
		for _, ref := range r.SourceEvidenceIDs {
			member := false
			for _, want := range serviceStored(t, f, a.SessionID).SourceEvidenceIDs {
				member = member || ref == want
			}
			if !member {
				t.Fatal("foreign source", r)
			}
		}
	}
	serviceClosed(t, f, a.SessionID)
	serviceClosed(t, f, b.SessionID)
	t.Logf("installed %s@%s; live first frame evidence=%s; stable high=%s", f.plugin.ID, f.plugin.Version, recordsA[len(recordsA)-1].EvidenceID, frozen.HighWatermark)
}
func TestFlowStreamServiceTerminalHalfFrameCancelDisableAndForeignScopes(t *testing.T) {
	for _, mode := range []string{"half-frame", "cancel", "disable"} {
		t.Run(mode, func(t *testing.T) {
			f := serviceSetup(t)
			wire := serviceWire(t, "/fixture/later")
			finish := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(finish) }) }
			defer release()
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/grpc+proto")
				w.Write(wire[:2])
				w.(http.Flusher).Flush()
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
				if mode != "half-frame" {
					w.Write(wire[2:])
				}
			}))
			t.Cleanup(origin.Close)
			client := serviceProxy(t, f)
			response := serviceResponse(t, f, client, origin.URL, "x")
			if _, err := io.ReadFull(response.Body, make([]byte, 2)); err != nil {
				t.Fatal(err)
			}
			flow := serviceFlow(t, f, "x")
			session, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
			if err != nil {
				t.Fatal(err)
			}
			serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.Pending })
			foreign := f.p
			foreign.ID = "other"
			if _, release, err := f.s.Read(f.ctx, "w", foreign, StreamReadRequest{SessionID: session.SessionID}); err == nil {
				release()
				t.Fatal("foreign principal read")
			}
			if _, release, err := f.s.Read(f.ctx, "other", f.p, StreamReadRequest{SessionID: session.SessionID}); err == nil {
				release()
				t.Fatal("foreign workspace read")
			}
			if err := f.s.CloseSession(f.ctx, "w", foreign, session.SessionID); err == nil {
				t.Fatal("foreign close")
			}
			if mode == "cancel" {
				if err := f.s.CloseSession(f.ctx, "w", f.p, session.SessionID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "disable" {
				if _, err := (extensions.Manager{Root: f.db.Root}).Enable(f.plugin.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			release()
			io.Copy(io.Discard, response.Body)
			page, records := serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
			if page.Session.Complete || page.Session.Status != "partial" {
				t.Fatal(page)
			}
			if mode == "half-frame" && (!page.Session.Pending || !recordsContain(records, "INCOMPLETE_FRAME")) {
				t.Fatal("half frame hidden", page, records)
			}
			if mode == "disable" && (page.Session.Error == nil || !strings.Contains(page.Session.Error.Message, "PLUGIN_DISABLED")) {
				t.Fatal(page)
			}
			serviceClosed(t, f, session.SessionID)
		})
	}
}
func TestFlowStreamServiceRejectsNotReadyForeignContextAndClosedOwner(t *testing.T) {
	f := serviceSetup(t)
	flow := contracts.Flow{FlowID: "not-ready", SessionID: "source", BindingID: "binding", Lifecycle: "open", Method: "POST", URL: "https://fixture.invalid/test", SourceLevel: "L2", At: store.Now()}
	if err := f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID)); err == nil || err.Error() != "NETWORK_STREAM_DECODER_NOT_READY" {
		t.Fatal(err)
	}
	flow.Status = 200
	if err := f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	q := serviceQ(f, flow.FlowID)
	q.ContextID = "foreign"
	if err := f.db.Put(f.ctx, "network_decoder_context", q.ContextID, "w", contracts.NetworkDecoderContext{ContextID: q.ContextID, WorkspaceID: "w", PluginID: "other", PluginVersion: q.PluginVersion, DecoderID: q.DecoderID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Open(f.ctx, "w", f.p, q); err == nil || err.Error() != "NETWORK_DECODER_CONTEXT_SCOPE_MISMATCH" {
		t.Fatal(err)
	}
	if err := f.s.CloseOwned(f.ctx, f.p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID)); err == nil || err.Error() != "NETWORK_STREAM_DECODER_OWNER_CLOSED" {
		t.Fatal(err)
	}
	rows, err := f.db.List(f.ctx, "network_decode_stream", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestFlowStreamServiceCloseOwnedAndEngineCloseDrainOnlyTheirAdmissions(t *testing.T) {
	f := serviceSetup(t)
	flow := contracts.Flow{FlowID: "owned-idle", SessionID: "source", BindingID: "binding", Lifecycle: "open", Method: "POST", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", Status: 200, SourceLevel: "L2", At: store.Now()}
	if err := f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	one, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	two, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	other := f.p
	other.ID = "independent-reader"
	neighbor, err := f.s.Open(f.ctx, "w", other, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.CloseOwned(f.ctx, f.p.ID); err != nil {
		t.Fatal(err)
	}
	serviceClosed(t, f, one.SessionID)
	serviceClosed(t, f, two.SessionID)
	active := serviceStored(t, f, neighbor.SessionID)
	if active.State != "open" || active.ProcessOwner == nil || syscall.Kill(active.ProcessOwner.PID, 0) != nil {
		t.Fatal("owner close cancelled neighboring principal", active)
	}
	if err = f.s.Close(f.ctx); err != nil {
		t.Fatal(err)
	}
	serviceClosed(t, f, neighbor.SessionID)
	if _, err = f.s.Open(f.ctx, "w", other, serviceQ(f, flow.FlowID)); err == nil || err.Error() != "NETWORK_STREAM_DECODER_OWNER_CLOSED" {
		t.Fatal(err)
	}
}
