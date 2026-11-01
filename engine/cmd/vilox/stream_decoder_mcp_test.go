package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/processgroup"
)

type decoderMCPWire struct {
	ctx      context.Context
	input    *io.PipeWriter
	messages chan protocolMessage
	done     chan int
	readErr  chan error
	nextID   int
	closed   bool
}

func newDecoderMCPWire(t *testing.T, ctx context.Context, bootstrap *client.Client) *decoderMCPWire {
	t.Helper()
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	w := &decoderMCPWire{ctx: ctx, input: writer, messages: make(chan protocolMessage), done: make(chan int, 1), readErr: make(chan error, 1)}
	go func() {
		code := serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { return bootstrap, nil }, "")
		output.Close()
		w.done <- code
	}()
	go func() {
		defer close(w.messages)
		defer reader.Close()
		decoder := json.NewDecoder(reader)
		for {
			var message protocolMessage
			if err := decoder.Decode(&message); err != nil {
				w.readErr <- err
				return
			}
			select {
			case w.messages <- message:
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() { w.eof(t) })
	result := w.call(t, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "decoder-eof-fixture", "version": "1"}})
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatal("real stdio initialization failed", result)
	}
	if err := json.NewEncoder(w.input).Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *decoderMCPWire) call(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	w.nextID++
	if err := json.NewEncoder(w.input).Encode(map[string]any{"jsonrpc": "2.0", "id": w.nextID, "method": method, "params": params}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case message, ok := <-w.messages:
			if !ok {
				t.Fatal("MCP ended before response", method)
			}
			if message.Method != "" {
				continue
			}
			if message.ID != float64(w.nextID) || message.Error != nil || message.Result["isError"] == true {
				t.Fatal("MCP request failed", method, message)
			}
			return message.Result
		case <-w.ctx.Done():
			t.Fatal("stdio fixture deadline", method, w.ctx.Err())
		}
	}
}

func (w *decoderMCPWire) tool(t *testing.T, method string, params map[string]any, value any) {
	t.Helper()
	result := w.call(t, "tools/call", semanticTool(method, params))
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatal("invalid MCP content", result)
	}
	text, ok := content[0].(map[string]any)["text"].(string)
	if !ok || contracts.DecodeJSON([]byte(text), value) != nil {
		t.Fatal("invalid MCP JSON payload", result)
	}
}

// This closes only stdin. The production serveMCP cleanup must revoke its own
// delegated principal and reap decoders; no explicit decoder-close RPC is sent.
func (w *decoderMCPWire) eof(t *testing.T) {
	t.Helper()
	if w.closed {
		return
	}
	w.closed = true
	w.input.Close()
	for {
		select {
		case _, ok := <-w.messages:
			if ok {
				continue
			}
			select {
			case err := <-w.readErr:
				if err != io.EOF {
					t.Error("MCP output did not close normally", err)
				}
			default:
			}
			select {
			case code := <-w.done:
				if code != 0 {
					t.Error("MCP EOF cleanup failed", code)
				}
			case <-w.ctx.Done():
				t.Error("MCP did not join EOF cleanup", w.ctx.Err())
			}
			return
		case <-w.ctx.Done():
			t.Error("MCP did not close its stdio reader", w.ctx.Err())
			return
		}
	}
}

type decoderMCPStored struct {
	contracts.NetworkDecoderStreamSession
	ProcessOwner *devicestream.HostOwner `json:"processOwner"`
}

func TestMCPStreamDecoderEOFReapsOnlyItsPrincipalThroughFormalAuthClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	t.Cleanup(cancel)
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "decoder stdio EOF")
	var policy contracts.Workspace
	if _, err := h.db.Get(ctx, "workspace", workspace, &policy); err != nil {
		t.Fatal(err)
	}
	policy.Policy["mcp"] = map[string]any{"view": true, "network": true}
	if err := h.db.Put(ctx, "workspace", workspace, workspace, policy); err != nil {
		t.Fatal(err)
	}
	service := flowdecode.NewFlowStreamService(h.db, h.server.Evidence, h.network)
	h.server.DecodeStreams = service
	t.Cleanup(func() {
		if err := service.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "generic-stream-decoder", Name: "Generic JSONL fixture", Version: "1.0.0", Kind: "cli", Command: "generic-stream", Entrypoint: "stream.py", Runtime: "python3", Commands: []extensions.Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "output.json"}}}
	raw, _ := json.Marshal(manifest)
	program := `import json,os,sys
sequence="0"
for line in sys.stdin:
    r=json.loads(line)
    refs=[]
    sections=[]
    if r["type"]=="chunk":
        sequence=r["chunk"]["sequence"]
        refs=[r["chunk"]["evidenceId"]]
        sections=[{"id":"wire","kind":"metadata","title":"Captured bytes","status":"decoded","evidenceIds":refs,"data":{"bodyBase64":r["chunk"]["bodyBase64"],"pid":os.getpid(),"group":os.getpgrp()}}]
    out={"schemaVersion":1,"flowId":r["flowId"],"status":"decoded","sections":sections}
    print(json.dumps({"type":r["type"],"flowId":r["flowId"],"sequence":sequence,"pending":False,"terminal":r["type"]=="end","complete":r.get("complete",False),"sourceEvidenceIds":refs,"output":out}),flush=True)
`
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(program), "output.json": []byte(`{"type":"object"}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugin, err := (extensions.Manager{Root: h.db.Root}).Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := []byte("data: first🙂\n\n"), []byte("data: neighbor survived\n\n")
	next, finish := make(chan struct{}), make(chan struct{})
	var nextOnce, finishOnce sync.Once
	releaseNext := func() { nextOnce.Do(func() { close(next) }) }
	releaseFinish := func() { finishOnce.Do(func() { close(finish) }) }
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write(first)
		w.(http.Flusher).Flush()
		select {
		case <-next:
		case <-r.Context().Done():
			return
		}
		w.Write(second)
		w.(http.Flusher).Flush()
		select {
		case <-finish:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	t.Cleanup(func() { releaseNext(); releaseFinish() })
	network, err := h.network.Open(ctx, netplane.Session{WorkspaceID: workspace, DeviceID: "fixture-source", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + network.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	request, _ := http.NewRequestWithContext(ctx, "GET", origin.URL+"/generic-stream", nil)
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	got := make([]byte, len(first))
	if _, err := io.ReadFull(response.Body, got); err != nil || !bytes.Equal(got, first) {
		t.Fatal("real proxy did not forward initial bytes", got, err)
	}
	var flow contracts.Flow
	for flow.Status == 0 || flow.StreamChunkCount == 0 {
		wake := h.db.Wake()
		flows, err := h.network.BindingFlows(ctx, workspace, network.BindingID)
		if err != nil || len(flows) > 1 {
			t.Fatal(flows, err)
		}
		if len(flows) == 1 {
			flow = flows[0]
		}
		if flow.Status != 0 && flow.StreamChunkCount > 0 {
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("real proxy chunk was not published", ctx.Err())
		}
	}
	if flow.Lifecycle != "open" {
		t.Fatal("source ended before stdio opened its decoder", flow)
	}
	// Both principals decode the same live Flow. Retiring one reader must not
	// close the shared source or the independently owned neighboring decoder.
	wires := []*decoderMCPWire{newDecoderMCPWire(t, ctx, h.mcp), newDecoderMCPWire(t, ctx, h.mcp)}
	sessions := make([]contracts.NetworkDecoderStreamSession, 2)
	stored := make([]decoderMCPStored, 2)
	cursors, payloads := make([]string, 2), make([][]byte, 2)
	readThrough := func(index int, expected []byte) {
		for !bytes.Equal(payloads[index], expected) {
			var page contracts.NetworkDecoderStreamPage
			wires[index].tool(t, "network.decodeStream.read", map[string]any{"params": map[string]any{"sessionId": sessions[index].SessionID, "cursor": cursors[index], "limit": 1, "wait": true}}, &page)
			if err := contracts.Validate("NetworkDecoderStreamPage", page); err != nil || page.Session.State != "open" {
				t.Fatal("live read lost its formal contract", page, err)
			}
			for _, record := range page.Records {
				for _, section := range record.Output.Sections {
					body, err := base64.StdEncoding.DecodeString(section.Data["bodyBase64"].(string))
					pid, valid := contracts.JSONInteger(section.Data["pid"])
					group, groupValid := contracts.JSONInteger(section.Data["group"])
					if err != nil || !valid || !groupValid || int(pid) != stored[index].ProcessOwner.PID || group != pid || len(record.SourceEvidenceIDs) != 1 || len(section.EvidenceIDs) != 1 || record.SourceEvidenceIDs[0] != section.EvidenceIDs[0] {
						t.Fatal("decoded bytes did not come from the actual owned group and evidence", record, err)
					}
					payloads[index] = append(payloads[index], body...)
				}
			}
			if !bytes.HasPrefix(expected, payloads[index]) {
				t.Fatal("decoder repeated or fabricated wire bytes", string(payloads[index]), string(expected))
			}
			cursors[index] = page.NextCursor
			if cursors[index] == "" {
				cursors[index] = page.ResumeCursor
			}
		}
	}
	for index, wire := range wires {
		var selected map[string]any
		wire.tool(t, "workspace.select", map[string]any{"workspaceId": workspace}, &selected)
		wire.tool(t, "network.decodeStream.open", map[string]any{"params": map[string]any{"flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": "details"}}, &sessions[index])
		if _, err := h.db.GetInWorkspace(ctx, "network_decode_stream", sessions[index].SessionID, workspace, &stored[index]); err != nil || stored[index].ProcessOwner == nil {
			t.Fatal("real decoder PID was not durably owned", stored[index], err)
		}
		readThrough(index, first)
	}
	if sessions[0].PrincipalID == sessions[1].PrincipalID || stored[0].ProcessOwner.PID == stored[1].ProcessOwner.PID {
		t.Fatal("connections shared their principal or process", sessions, stored)
	}
	assertClosed := func(index int) {
		t.Helper()
		var value decoderMCPStored
		if _, err := h.db.GetInWorkspace(ctx, "network_decode_stream", sessions[index].SessionID, workspace, &value); err != nil {
			t.Fatal(err)
		}
		var closure contracts.ResourceClosure
		if _, err := h.db.GetInWorkspace(ctx, "closure", value.ResourceID, workspace, &closure); err != nil {
			t.Fatal(err)
		}
		gone, err := processgroup.Gone(stored[index].ProcessOwner.PID)
		if err != nil || !gone || syscall.Kill(stored[index].ProcessOwner.PID, 0) != syscall.ESRCH || value.State != "closed" || value.Complete || closure.Status != "closed" || closure.ProofRef != "decoder-process-group-reaped:"+value.SessionID {
			t.Fatal("EOF did not prove decoder group retirement", value, closure, gone, err)
		}
		var principal authz.Principal
		if _, err := h.db.Get(ctx, "principal", value.PrincipalID, &principal); err != nil || !principal.Revoked {
			t.Fatal("EOF bypassed formal principal revocation", principal, err)
		}
		var revokedAt, closedAt int64
		if err := h.db.DB.QueryRowContext(ctx, "SELECT seq FROM events WHERE workspace=? AND kind='auth.mcp_closed' AND subject=?", workspace, value.PrincipalID).Scan(&revokedAt); err != nil {
			t.Fatal(err)
		}
		if err := h.db.DB.QueryRowContext(ctx, "SELECT seq FROM events WHERE workspace=? AND kind='network.decoder_stream_closed' AND subject=?", workspace, value.SessionID).Scan(&closedAt); err != nil || closedAt <= revokedAt {
			t.Fatal("decoder closure preceded principal revocation", revokedAt, closedAt, err)
		}
		t.Log("formal MCP EOF reaped pid/group", strconv.Itoa(stored[index].ProcessOwner.PID), "principal", value.PrincipalID, "proof", closure.ProofRef)
	}
	wires[0].eof(t)
	assertClosed(0)
	var neighbor decoderMCPStored
	if _, err := h.db.GetInWorkspace(ctx, "network_decode_stream", sessions[1].SessionID, workspace, &neighbor); err != nil || neighbor.State != "open" || syscall.Kill(stored[1].ProcessOwner.PID, 0) != nil {
		t.Fatal("EOF retired the neighboring principal's stream", neighbor, err)
	}
	var neighborClosure contracts.ResourceClosure
	if _, err := h.db.GetInWorkspace(ctx, "closure", neighbor.ResourceID, workspace, &neighborClosure); err != nil || neighborClosure.Status != "pending" || neighborClosure.ProofRef != "" {
		t.Fatal("EOF prematurely sealed the neighboring closure", neighborClosure, err)
	}
	var principal authz.Principal
	if _, err := h.db.Get(ctx, "principal", sessions[1].PrincipalID, &principal); err != nil || principal.Revoked {
		t.Fatal("EOF revoked the neighboring principal", principal, err)
	}
	releaseNext()
	got = make([]byte, len(second))
	if _, err := io.ReadFull(response.Body, got); err != nil || !bytes.Equal(got, second) {
		t.Fatal("EOF closed the shared source transport", got, err)
	}
	readThrough(1, append(append([]byte{}, first...), second...))
	wires[1].eof(t)
	assertClosed(1)
}
