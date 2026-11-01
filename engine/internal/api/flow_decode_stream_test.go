package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/netplane"
)

const apiStreamDecoder = `import sys,json,os
root=os.environ['VILOX_PLUGIN_ROOT']
with open(os.path.join(root,'starts'),'a') as f:f.write(str(os.getpid())+'\n')
sequence='0'
for line in sys.stdin:
 r=json.loads(line);sections=[];refs=[]
 if r['type']=='chunk':
  c=r['chunk'];sequence=c['sequence'];refs=[c['evidenceId']]
  sections=[{'id':'bytes-'+sequence,'kind':'generic','title':'Original stream bytes','status':'decoded','evidenceIds':refs,'data':{'bodyBase64':c['bodyBase64'],'hash':c['hash'],'offset':c['offset'],'direction':c['direction']}}]
 out={'type':r['type'],'flowId':r['flowId'],'sequence':sequence,'pending':False,'terminal':r['type']=='end','complete':r.get('complete',False),'sourceEvidenceIds':refs,'output':{'schemaVersion':1,'flowId':r['flowId'],'status':'decoded','sections':sections}}
 print(json.dumps(out),flush=True)
 if r['type']=='end':break
`

type apiStreamFixture struct {
	t        *testing.T
	ctx      context.Context
	s        *Server
	token    string
	plugin   extensions.Installed
	network  contracts.NetworkSession
	flow     contracts.Flow
	response *http.Response
	finish   func()
	eof      chan struct{}
}

func newAPIStreamFixture(t *testing.T) *apiStreamFixture {
	t.Helper()
	s, token := testAPI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	for _, workspace := range []string{"w", "other"} {
		if err := s.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace, Policy: map[string]any{"mcp": map[string]any{"view": true, "network": true}}, Evidence: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	s.DecodeStreams = flowdecode.NewFlowStreamService(s.Store, s.Evidence, s.Net)
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.DecodeStreams.Close(closeCtx); err != nil {
			t.Error(err)
		}
		if err := s.Net.Close(); err != nil {
			t.Error(err)
		}
	})
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "generic-stream-decoder", Name: "Generic stream decoder", Version: "1.0.0", Kind: "cli", Command: "generic-stream", Entrypoint: "stream.py", Runtime: "python3", Commands: []extensions.Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "output.json"}}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(apiStreamDecoder), "output.json": []byte(`{"type":"object"}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugin, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &apiStreamFixture{t: t, ctx: ctx, s: s, token: token, plugin: plugin, eof: make(chan struct{})}
	f.rpc(token, "network.open", "w", client.RequestID(), map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"}, "NetworkSession", &f.network)
	finish := make(chan struct{})
	var once sync.Once
	f.finish = func() { once.Do(func() { close(finish) }) }
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(f.eof)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first Ω\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-finish:
			io.WriteString(w, "data: second 🙂\n\n")
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	t.Cleanup(f.finish)
	proxy, err := url.Parse("http://" + f.network.Address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.response, err = (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.response.Body.Close() })
	for {
		wake := s.Store.Wake()
		flows, err := s.Net.BindingFlows(ctx, "w", f.network.BindingID)
		if err != nil {
			t.Fatal(err)
		}
		if len(flows) == 1 && flows[0].Status == 200 {
			f.flow = flows[0]
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("real proxy never published response headers", ctx.Err())
		case <-wake:
		}
	}
	return f
}

type streamInspectWriter struct {
	*httptest.ResponseRecorder
	inspect func()
}

func (w *streamInspectWriter) Write(body []byte) (int, error) {
	if w.inspect != nil {
		w.inspect()
	}
	return w.ResponseRecorder.Write(body)
}

func (f *apiStreamFixture) raw(token, method, workspace, id string, params map[string]any, inspect func()) (int, contracts.APIResponse) {
	f.t.Helper()
	body, err := json.Marshal(contracts.APIRequest{Method: method, WorkspaceID: workspace, RequestID: id, Params: params})
	if err != nil {
		f.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body)).WithContext(f.ctx)
	r.Header.Set("Authorization", "Bearer "+token)
	w := &streamInspectWriter{ResponseRecorder: httptest.NewRecorder(), inspect: inspect}
	f.s.rpc(w, r)
	var wire any
	if err := contracts.DecodeJSON(w.Body.Bytes(), &wire); err != nil {
		f.t.Fatal(err)
	}
	if err := contracts.Validate("APIResponse", wire); err != nil {
		f.t.Fatal("invalid public RPC envelope", method, string(w.Body.Bytes()), err)
	}
	var reply contracts.APIResponse
	if err := contracts.DecodeJSON(w.Body.Bytes(), &reply); err != nil {
		f.t.Fatal(err)
	}
	return w.Code, reply
}

func (f *apiStreamFixture) rpc(token, method, workspace, id string, params map[string]any, schema string, target any) contracts.APIResponse {
	f.t.Helper()
	status, reply := f.raw(token, method, workspace, id, params, nil)
	if status != 200 || reply.Error.Code != "" {
		f.t.Fatal(method, status, reply.Error)
	}
	if schema != "" {
		if err := contracts.Validate(schema, reply.Result); err != nil {
			f.t.Fatal("invalid public result", method, schema, reply.Result, err)
		}
	}
	if target != nil {
		raw, err := json.Marshal(reply.Result)
		if err != nil || contracts.DecodeJSON(raw, target) != nil {
			f.t.Fatal("cannot decode public result", method, err)
		}
	}
	return reply
}

func (f *apiStreamFixture) open(token, requestID string) contracts.NetworkDecoderStreamSession {
	f.t.Helper()
	var session contracts.NetworkDecoderStreamSession
	f.rpc(token, "network.decodeStream.open", "w", requestID, map[string]any{"flowId": f.flow.FlowID, "pluginId": f.plugin.ID, "pluginVersion": f.plugin.Version, "decoderId": "details"}, "NetworkDecoderStreamSession", &session)
	return session
}

func (f *apiStreamFixture) read(token, id, cursor string, wait bool) contracts.NetworkDecoderStreamPage {
	f.t.Helper()
	var page contracts.NetworkDecoderStreamPage
	f.rpc(token, "network.decodeStream.read", "w", "", map[string]any{"sessionId": id, "cursor": cursor, "wait": wait}, "NetworkDecoderStreamPage", &page)
	for _, record := range page.Records {
		if err := contracts.Validate("NetworkDecoderStreamRecord", record); err != nil {
			f.t.Fatal(err)
		}
	}
	return page
}

func (f *apiStreamFixture) chunk(token, id string) contracts.NetworkDecoderStreamRecord {
	f.t.Helper()
	cursor := ""
	for {
		page := f.read(token, id, cursor, true)
		for _, record := range page.Records {
			if record.Type == "chunk" {
				return record
			}
		}
		if page.Session.State != "open" {
			f.t.Fatal("decoder ended before the live source chunk", page)
		}
		cursor = page.ResumeCursor
		if page.NextCursor != "" {
			cursor = page.NextCursor
		}
	}
}

func (f *apiStreamFixture) stored(id string) (contracts.NetworkDecoderStreamSession, *devicestream.HostOwner) {
	f.t.Helper()
	var stored struct {
		contracts.NetworkDecoderStreamSession
		ProcessOwner *devicestream.HostOwner `json:"processOwner"`
	}
	if _, err := f.s.Store.GetInWorkspace(f.ctx, "network_decode_stream", id, "w", &stored); err != nil {
		f.t.Fatal(err)
	}
	return stored.NetworkDecoderStreamSession, stored.ProcessOwner
}

func (f *apiStreamFixture) reaped(id string) {
	f.t.Helper()
	session, owner := f.stored(id)
	var closure contracts.ResourceClosure
	if _, err := f.s.Store.GetInWorkspace(f.ctx, "closure", session.ResourceID, "w", &closure); err != nil {
		f.t.Fatal(err)
	}
	if session.State != "closed" || owner == nil || !errors.Is(syscall.Kill(owner.PID, 0), syscall.ESRCH) || closure.Status != "closed" || closure.ProofRef == "" || !closure.Critical || !closure.RequiredForVerdict {
		f.t.Fatal("real decoder retirement was not proven", session, owner, closure)
	}
}

func TestNetworkDecodeStreamRPCStreamsBeforeEOFWithExactSourceAndIdempotency(t *testing.T) {
	f := newAPIStreamFixture(t)
	var catalog []contracts.NetworkDecoder
	catalogReply := f.rpc(f.token, "network.decoders", "w", "", map[string]any{}, "", &catalog)
	if len(catalog) != 1 || !catalog[0].Streaming || catalog[0].PluginID != f.plugin.ID {
		t.Fatal("stream declaration missing from public catalog", catalog)
	}
	for _, wire := range catalogReply.Result.([]any) {
		if err := contracts.Validate("NetworkDecoder", wire); err != nil {
			t.Fatal("invalid original catalog wire", err)
		}
	}
	id := client.RequestID()
	session := f.open(f.token, id)
	again := f.open(f.token, id)
	if !reflect.DeepEqual(again, session) {
		t.Fatal("same requestId did not return its exact original open response", session, again)
	}
	record := f.chunk(f.token, session.SessionID)
	select {
	case <-f.eof:
		t.Fatal("first decoded source arrived only after origin EOF")
	default:
	}
	starts, err := os.ReadFile(filepath.Join(f.plugin.Directory, "starts"))
	if err != nil || len(strings.Fields(string(starts))) != 1 {
		t.Fatal("same open request started another actual decoder", string(starts), err)
	}
	if len(record.SourceEvidenceIDs) != 1 || len(record.Output.Sections) != 1 || !reflect.DeepEqual(record.Output.Sections[0].EvidenceIDs, record.SourceEvidenceIDs) {
		t.Fatal("decoded result lost its source identity", record)
	}
	data := record.Output.Sections[0].Data
	body, item, release, err := f.s.Evidence.ReadOwned(f.ctx, record.SourceEvidenceIDs[0], "w")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if string(body) != "data: first Ω\n\n" || data["bodyBase64"] != base64.StdEncoding.EncodeToString(body) || data["hash"] != digest.Hash(body) || item.Kind != "network_stream_body" {
		t.Fatal("decoder changed or invented original streaming bytes", string(body), record)
	}
	var source contracts.NetworkStreamPage
	f.rpc(f.token, "network.streamChunks", "w", "", map[string]any{"flowId": f.flow.FlowID}, "NetworkStreamPage", &source)
	if len(source.Chunks) != 1 || source.Chunks[0].EvidenceID != item.EvidenceID || source.Chunks[0].Sequence != record.SourceSequence || source.Chunks[0].BindingID != f.flow.BindingID || source.Chunks[0].SessionID != f.network.SessionID {
		t.Fatal("decoder source is not the authoritative captured chunk", source, record)
	}
	f.finish()
	if _, err = io.Copy(io.Discard, f.response.Body); err != nil {
		t.Fatal(err)
	}
	for {
		wake := f.s.Store.Wake()
		stored, _ := f.stored(session.SessionID)
		if stored.State == "closed" {
			if !stored.Complete {
				t.Fatal("complete real source was not preserved", stored)
			}
			break
		}
		select {
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-wake:
		}
	}
	f.reaped(session.SessionID)
	state := f.s.Store.EvidenceState()
	writes := 0
	status, reply := f.raw(f.token, "network.decodeStream.read", "w", "", map[string]any{"sessionId": session.SessionID}, func() {
		state.ReadGate.Lock()
		used := state.ReadBytes
		state.ReadGate.Unlock()
		if used == 0 {
			t.Error("RPC released output evidence before writing its actual serialized response")
		}
		writes++
	})
	if status != 200 || reply.Error.Code != "" || writes == 0 {
		t.Fatal(status, reply.Error, writes)
	}
	if err := contracts.Validate("NetworkDecoderStreamPage", reply.Result); err != nil {
		t.Fatal(err)
	}
	state.ReadGate.Lock()
	used := state.ReadBytes
	state.ReadGate.Unlock()
	if used != 0 {
		t.Fatal("RPC serialization leaked its evidence read reservation", used)
	}
}

func TestNetworkDecodeStreamRPCRejectsForeignOwnersAndCannotCloseUnknownProducer(t *testing.T) {
	f := newAPIStreamFixture(t)
	session := f.open(f.token, client.RequestID())
	f.chunk(f.token, session.SessionID)
	foreign, err := f.s.Auth.Client(f.ctx, "foreign-stream-reader", "desktop", []string{"view", "network.manual"})
	if err != nil {
		t.Fatal(err)
	}
	_, outside := f.raw(f.token, "network.decodeStream.open", "other", client.RequestID(), map[string]any{"flowId": f.flow.FlowID, "pluginId": f.plugin.ID, "pluginVersion": f.plugin.Version, "decoderId": "details"}, nil)
	if outside.Error.Code == "" || outside.Result != nil {
		t.Fatal("another workspace opened a foreign captured flow", outside)
	}
	for _, method := range []string{"network.decodeStream.read", "network.decodeStream.close"} {
		for _, boundary := range []string{"principal", "workspace"} {
			t.Run(method+"/"+boundary, func(t *testing.T) {
				token, workspace, requestID := f.token, "w", ""
				if boundary == "principal" {
					token = foreign
				} else {
					workspace = "other"
				}
				if method == "network.decodeStream.close" {
					requestID = client.RequestID()
				}
				_, reply := f.raw(token, method, workspace, requestID, map[string]any{"sessionId": session.SessionID}, nil)
				if reply.Error.Code == "" || reply.Result != nil {
					t.Fatal("foreign request exposed or closed the owned decoder", reply)
				}
			})
		}
	}
	owned := f.s.DecodeStreams
	peer := flowdecode.NewFlowStreamService(f.s.Store, f.s.Evidence, f.s.Net)
	var reply contracts.APIResponse
	func() {
		f.s.DecodeStreams = peer
		defer func() { f.s.DecodeStreams = owned }()
		_, reply = f.raw(f.token, "network.decodeStream.close", "w", client.RequestID(), map[string]any{"sessionId": session.SessionID}, nil)
	}()
	if err := peer.Close(f.ctx); err != nil {
		t.Fatal(err)
	}
	if reply.Error.Code != "NETWORK_STREAM_DECODER_RECOVERY_REQUIRED" || reply.Result != nil {
		t.Fatal("process-unowned API instance falsely reported closure", reply)
	}
	stored, owner := f.stored(session.SessionID)
	var closure contracts.ResourceClosure
	if _, err := f.s.Store.Get(f.ctx, "closure", session.ResourceID, &closure); err != nil || stored.State != "open" || owner == nil || syscall.Kill(owner.PID, 0) != nil || closure.Status == "closed" || closure.ProofRef != "" {
		t.Fatal("unconfirmed close changed original retirement facts", stored, closure, err)
	}
	var closed contracts.NetworkDecoderStreamCloseResult
	f.rpc(f.token, "network.decodeStream.close", "w", client.RequestID(), map[string]any{"sessionId": session.SessionID}, "NetworkDecoderStreamCloseResult", &closed)
	if !closed.Closed {
		t.Fatal(closed)
	}
	f.reaped(session.SessionID)
}

func TestNetworkDecodeStreamMCPClosureRPCActuallyReapsOnlyItsDecoder(t *testing.T) {
	f := newAPIStreamFixture(t)
	bootstrap, err := f.s.Auth.Client(f.ctx, "decoder-mcp-bootstrap", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	var grant map[string]any
	f.rpc(bootstrap, "auth.delegateMcp", "w", client.RequestID(), map[string]any{}, "", &grant)
	delegated := grant["token"].(string)
	owned := f.open(delegated, client.RequestID())
	neighbor := f.open(f.token, client.RequestID())
	f.chunk(delegated, owned.SessionID)
	f.chunk(f.token, neighbor.SessionID)
	var result mcpCloseResult
	f.rpc(delegated, "auth.closeMcp", "", client.RequestID(), map[string]any{}, "", &result)
	if !result.Revoked || len(result.CleanupErrors) != 0 || len(result.RemainingSessionIDs) != 0 || len(result.RemainingHoldIDs) != 0 {
		t.Fatal("MCP cleanup returned before actual decoder retirement", result)
	}
	f.reaped(owned.SessionID)
	other, owner := f.stored(neighbor.SessionID)
	if other.State != "open" || owner == nil || syscall.Kill(owner.PID, 0) != nil {
		t.Fatal("MCP cleanup retired another principal's decoder", other, owner)
	}
	_, reply := f.raw(delegated, "network.decodeStream.read", "w", "", map[string]any{"sessionId": owned.SessionID}, nil)
	if reply.Error.Code == "" {
		t.Fatal("EOF cleanup credential remained usable", reply)
	}
	var network contracts.NetworkSession
	if _, err := f.s.Store.Get(f.ctx, "network_session", f.network.SessionID, &network); err != nil || network.State != f.network.State {
		t.Fatal("MCP cleanup closed the desktop-owned source capture", network, err)
	}
	starts, err := os.ReadFile(filepath.Join(f.plugin.Directory, "starts"))
	if err != nil || len(strings.Fields(string(starts))) != 2 {
		t.Fatal(strconv.Quote(string(starts)), err)
	}
}
