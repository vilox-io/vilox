package main

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"google.golang.org/protobuf/encoding/protowire"
)

func mossPayload(t *testing.T, path string) []byte {
	t.Helper()
	schemas, err := registry(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	protocol, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	body, err := protocol.Encode("bilibili.broadcast.v1.BroadcastFrame", json.RawMessage(`{"target_path":"`+path+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	return body
}
func chunk(flow, sequence, kind, direction, offset, id string, body []byte) extensions.DecoderStreamChunk {
	return extensions.DecoderStreamChunk{FlowID: flow, Sequence: sequence, Kind: kind, Direction: direction, Offset: offset, EvidenceID: id, Hash: digest.Hash(body), Body: body}
}
func installFlowStream(t *testing.T) (extensions.Manager, extensions.Installed) {
	t.Helper()
	source := t.TempDir()
	engine, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(source, "vilox-bilibili"), "./internal/netplane/bilibili/cmd/vilox-bilibili")
	build.Dir = engine
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, name := range []string{"vilox-plugin.json", "flow.schema.json", "sdk.schema.json", "context.schema.json"} {
		data, err := os.ReadFile(filepath.Join(engine, "..", "extensions", "bilibili", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := extensions.Manager{Root: t.TempDir()}
	p, err := m.Install(t.Context(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, p
}
func TestInstalledMossFlowStreamInterleavesChunksWithoutEOFAndIsolatesFlows(t *testing.T) {
	m, p := installFlowStream(t)
	flow := contracts.Flow{FlowID: "one", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", Lifecycle: "open", RequestHeaders: map[string]string{"Grpc-Encoding": "zstd"}, ResponseHeaders: map[string]string{"Grpc-Encoding": "identity"}}
	first, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "flow-details", flow, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	flow.FlowID = "two"
	flow.ResponseHeaders = map[string]string{"Grpc-Encoding": "gzip"}
	second, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "flow-details", flow, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	request, _ := netplane.EncodeGRPC([]netplane.GRPCMessage{{Compressed: true, Body: mossPayload(t, "/fixture.Request/One")}}, "zstd")
	response, _ := netplane.EncodeGRPC([]netplane.GRPCMessage{{Body: mossPayload(t, "/fixture.Response/One")}}, "identity")
	other, _ := netplane.EncodeGRPC([]netplane.GRPCMessage{{Compressed: true, Body: mossPayload(t, "/fixture.Response/Two")}}, "gzip")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := first.Chunk(ctx, chunk("one", "1", "body", "request", "0", "request-prefix", request[:2]))
	if err != nil || !r.Pending || len(r.Output["sections"].([]any)) != 0 {
		t.Fatal(r, err)
	}
	r, err = second.Chunk(ctx, chunk("two", "1", "body", "response", "0", "other", other))
	if err != nil || r.Pending || !strings.Contains(streamJSON(t, r.Output), "/fixture.Response/Two") || strings.Contains(streamJSON(t, r.Output), "/fixture.Request/One") {
		t.Fatal(r, err)
	}
	r, err = first.Chunk(ctx, chunk("one", "2", "body", "response", "0", "response-complete", response))
	if err != nil || !r.Pending || !strings.Contains(streamJSON(t, r.Output), "/fixture.Response/One") {
		t.Fatal("complete response waited for unfinished request or EOF", r, err)
	}
	r, err = first.Chunk(ctx, chunk("one", "3", "body", "request", "2", "request-rest", request[2:]))
	if err != nil || r.Pending || !strings.Contains(streamJSON(t, r.Output), "/fixture.Request/One") {
		t.Fatal(r, err)
	}
	section := r.Output["sections"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(section["evidenceIds"], []any{"request-prefix", "request-rest"}) {
		t.Fatal("frame evidence contains unrelated direction or misses its prefix", section)
	}
	t.Logf("installed exact version %s@%s; split request frame references=%v; interleaved response did not enter refs", p.ID, p.Version, section["evidenceIds"])
	for _, stream := range []*extensions.DecoderStream{first, second} {
		end, err := stream.End(ctx, true)
		if err != nil || !end.Complete || !end.Terminal || syscall.Kill(stream.ProcessID(), 0) != syscall.ESRCH {
			t.Fatal(end, err)
		}
		t.Logf("flow=%s pid=%d terminal complete before EOF; child reaped", end.FlowID, stream.ProcessID())
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
}
func streamJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func runFlowStream(t *testing.T, flow contracts.Flow, events []extensions.DecoderStreamRequest) []extensions.DecoderStreamResponse {
	t.Helper()
	input, writer := io.Pipe()
	output, reader := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	t.Cleanup(func() { input.Close(); output.Close() })
	done := make(chan error, 1)
	go func() { done <- serveFlowStream(ctx, input, reader, ""); reader.Close() }()
	responses := make(chan extensions.DecoderStreamResponse)
	go func() {
		defer close(responses)
		decoder := json.NewDecoder(output)
		decoder.UseNumber()
		for {
			var r extensions.DecoderStreamResponse
			if err := decoder.Decode(&r); err != nil {
				return
			}
			select {
			case responses <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	all := append([]extensions.DecoderStreamRequest{{Type: "init", FlowID: flow.FlowID, Flow: &flow}}, events...)
	results := []extensions.DecoderStreamResponse{}
	for _, event := range all {
		if err := json.NewEncoder(writer).Encode(event); err != nil {
			t.Fatal(err)
		}
		select {
		case response, ok := <-responses:
			if !ok {
				t.Fatal("stream ended without response")
			}
			results = append(results, response)
		case <-time.After(5 * time.Second):
			t.Fatal("stream waited for EOF before acknowledging a chunk")
		}
	}
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return results
}
func TestMossFlowStreamTerminalPartialAndMalformedFraming(t *testing.T) {
	flow := contracts.Flow{FlowID: "flow", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel"}
	complete := true
	for _, body := range [][]byte{{0, 0}, {2, 0, 0, 0, 0}} {
		value := chunk("flow", "1", "body", "response", "0", "evidence", body)
		events := []extensions.DecoderStreamRequest{{Type: "chunk", FlowID: "flow", Chunk: &value}}
		if body[0] == 0 {
			events = append(events, extensions.DecoderStreamRequest{Type: "end", FlowID: "flow", Complete: &complete})
		}
		results := runFlowStream(t, flow, events)
		last := results[len(results)-1]
		if !last.Terminal || last.Complete || last.Output["status"] != "partial" || !strings.Contains(streamJSON(t, last), "evidence") {
			t.Fatal(last)
		}
		if body[0] == 0 && !last.Pending {
			t.Fatal("terminal partial header was hidden", last)
		}
	}
}
func TestMossFlowStreamWebsocketFragmentsControlsAndDeflateContext(t *testing.T) {
	flow := contracts.Flow{FlowID: "ws", URL: "https://fixture.invalid/sub?platform=web", RequestHeaders: map[string]string{"Sec-Websocket-Extensions": "permessage-deflate"}, ResponseHeaders: map[string]string{"Sec-Websocket-Extensions": "permessage-deflate"}}
	var buffer bytes.Buffer
	writer, err := flate.NewWriter(&buffer, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	compress := func(body []byte) []byte {
		t.Helper()
		buffer.Reset()
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := writer.Flush(); err != nil {
			t.Fatal(err)
		}
		result := bytes.Clone(buffer.Bytes())
		return result[:len(result)-4]
	}
	first := compress(mossPayload(t, "/fixture.Websocket/First"))
	second := compress(mossPayload(t, "/fixture.Websocket/Second"))
	batch := func(frames ...mossWebsocketFrame) []byte {
		raw, err := json.Marshal(map[string]any{"version": 2, "frames": frames, "truncated": false})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	a := chunk("ws", "1", "websocket", "response", "0", "ws-prefix", batch(mossWebsocketFrame{Direction: "response", Seq: 1, Opcode: 2, RSV1: true, Payload: first[:len(first)/2]}))
	b := chunk("ws", "2", "websocket", "response", "0", "ws-rest", batch(mossWebsocketFrame{Direction: "response", Seq: 2, Opcode: 9, Fin: true, Payload: []byte("ping")}, mossWebsocketFrame{Direction: "response", Seq: 3, Opcode: 0, Fin: true, Payload: first[len(first)/2:]}, mossWebsocketFrame{Direction: "response", Seq: 4, Opcode: 2, Fin: true, RSV1: true, Payload: second}))
	complete := true
	results := runFlowStream(t, flow, []extensions.DecoderStreamRequest{{Type: "chunk", FlowID: "ws", Chunk: &a}, {Type: "chunk", FlowID: "ws", Chunk: &b}, {Type: "end", FlowID: "ws", Complete: &complete}})
	if !results[1].Pending || results[2].Pending || results[2].Output["status"] != "decoded" || !strings.Contains(streamJSON(t, results[2]), "/fixture.Websocket/First") || !strings.Contains(streamJSON(t, results[2]), "/fixture.Websocket/Second") || !strings.Contains(streamJSON(t, results[2]), "WebSocket control") || !results[3].Complete {
		t.Fatal(results)
	}
	sections := results[2].Output["sections"].([]any)
	if !reflect.DeepEqual(sections[1].(map[string]any)["evidenceIds"], []any{"ws-prefix", "ws-rest"}) {
		t.Fatal(sections)
	}
}
func TestMossFlowStreamRejectsUnknownWebsocketCompressionAndOrphanContinuation(t *testing.T) {
	for _, frame := range []mossWebsocketFrame{{Direction: "response", Seq: 1, Opcode: 2, Fin: true, RSV1: true, Payload: []byte("opaque")}, {Direction: "response", Seq: 1, Opcode: 0, Fin: true, Payload: []byte("orphan")}} {
		body, _ := json.Marshal(map[string]any{"version": 2, "frames": []mossWebsocketFrame{frame}, "truncated": false})
		value := chunk("ws", "1", "websocket", "response", "0", "evidence", body)
		result := runFlowStream(t, contracts.Flow{FlowID: "ws", URL: "https://fixture.invalid/sub?platform=web"}, []extensions.DecoderStreamRequest{{Type: "chunk", FlowID: "ws", Chunk: &value}})[1]
		if !result.Terminal || result.Complete || result.Output["status"] != "partial" || !strings.Contains(streamJSON(t, result), "STREAM_PROTOCOL_ERROR") {
			t.Fatal(result)
		}
	}
}

func TestInstalledMossFlowStreamConsumesImmutableDescriptorContextAndWebsocketEvidence(t *testing.T) {
	m, p := installFlowStream(t)
	compiled, err := execute(t.Context(), "schema compile", []byte(`{"sources":{"demo.proto":"syntax=\"proto3\";package demo;message Event{string value=1;}"},"roots":["demo.proto"]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := bilibili.ImportDescriptor(compiled.(map[string]any)["descriptorBase64"].([]byte), "frozen-stream-fixture")
	if err != nil {
		t.Fatal(err)
	}
	configuration := mustJSON(t, bundle)
	anyBody := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "type.googleapis.com/demo.Event")
	anyBody = protowire.AppendBytes(protowire.AppendTag(anyBody, 2, protowire.BytesType), []byte{0x0a, 5, 'v', 'a', 'l', 'u', 'e'})
	frame := protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), anyBody)
	flow := contracts.Flow{FlowID: "context", URL: "https://fixture.invalid/sub?platform=web"}
	stream, init, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "flow-details", flow, configuration, nil)
	if err != nil || !strings.Contains(streamJSON(t, init.Output), "frozen-stream-fixture") {
		t.Fatal(init, err)
	}
	defer stream.Close()
	batch, _ := json.Marshal(map[string]any{"version": 2, "frames": []mossWebsocketFrame{{Direction: "response", Seq: 5, Opcode: 2, Fin: true, Payload: frame}}, "truncated": false})
	reply, err := stream.Chunk(t.Context(), chunk("context", "1", "websocket", "response", "0", "ws-evidence", batch))
	if err != nil || reply.Pending || reply.Terminal || reply.Output["status"] != "decoded" || !strings.Contains(streamJSON(t, reply.Output), `"value":"value"`) {
		t.Fatal(reply, err)
	}
	t.Logf("immutable context sha=%s; installed WebSocket decoded demo.Event; sourceEvidenceIds=%v", bundle.Source.SHA256, reply.SourceEvidenceIDs)
	if !reflect.DeepEqual(reply.SourceEvidenceIDs, []string{"ws-evidence"}) {
		t.Fatal(reply)
	}
	end, err := stream.End(t.Context(), false)
	if err != nil || end.Complete || !end.Terminal || end.Output["status"] != "partial" || syscall.Kill(stream.ProcessID(), 0) != syscall.ESRCH {
		t.Fatal(end, err)
	}
}

func TestMossFlowStreamPartialPayloadAndSharedChunkEvidence(t *testing.T) {
	flow := contracts.Flow{FlowID: "split", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", ResponseHeaders: map[string]string{"Grpc-Encoding": "zstd"}}
	one, err := netplane.EncodeGRPC([]netplane.GRPCMessage{{Compressed: true, Body: mossPayload(t, "/fixture.Split/First")}}, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	two, err := netplane.EncodeGRPC([]netplane.GRPCMessage{{Compressed: true, Body: mossPayload(t, "/fixture.Split/Second")}}, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	cut := len(one) / 2
	middle := append(bytes.Clone(one[cut:]), two[:3]...)
	a := chunk("split", "1", "body", "response", "0", "first-payload-prefix", one[:cut])
	b := chunk("split", "2", "body", "response", streamJSON(t, cut), "shared-middle", middle)
	c := chunk("split", "3", "body", "response", streamJSON(t, cut+len(middle)), "second-rest", two[3:])
	complete := true
	results := runFlowStream(t, flow, []extensions.DecoderStreamRequest{{Type: "chunk", FlowID: "split", Chunk: &a}, {Type: "chunk", FlowID: "split", Chunk: &b}, {Type: "chunk", FlowID: "split", Chunk: &c}, {Type: "end", FlowID: "split", Complete: &complete}})
	if !results[1].Pending || len(results[1].Output["sections"].([]any)) != 0 || !results[2].Pending || results[3].Pending || !results[4].Complete {
		t.Fatal(results)
	}
	for i, want := range [][]any{{"first-payload-prefix", "shared-middle"}, {"shared-middle", "second-rest"}} {
		sections := results[i+2].Output["sections"].([]any)
		if len(sections) != 1 || !reflect.DeepEqual(sections[0].(map[string]any)["evidenceIds"], want) {
			t.Fatal(sections)
		}
	}
}
