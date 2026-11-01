package flowdecode

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"dev.vilox/engine/internal/store"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func staticStreamFlow(t *testing.T, f *serviceFixture, id string, body []byte, declaredHash string) contracts.Flow {
	t.Helper()
	flow := contracts.Flow{FlowID: id, SessionID: "source-session", BindingID: "source-binding", DeviceID: "fixture", Method: "POST", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", Status: 200, Lifecycle: "closed", SourceLevel: "L2", At: store.Now(), Generation: "1", RequestComplete: true, RequestSize: "0", ResponseSize: strconv.Itoa(len(body)), ResponseHeaders: map[string]string{"Content-Type": "application/grpc+proto"}, StreamChunkCount: 1}
	_, release, err := f.ev.PutStagePinned(f.ctx, "w", []evidence.StageWrite{{Kind: "network_stream_body", Body: body}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		flow.StreamEvidenceRefs = []string{items[0].EvidenceID}
		hash := items[0].Hash
		if declaredHash != "" {
			hash = declaredHash
		}
		chunk := contracts.NetworkStreamChunk{ChunkID: store.ID("chunk"), FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, At: store.Now(), Sequence: "1", Kind: "body", Direction: "response", Offset: "0", EvidenceID: items[0].EvidenceID, Hash: hash, Size: strconv.Itoa(len(body))}
		return []store.Doc{{Kind: "flow", ID: flow.FlowID, Workspace: "w", Value: flow, CreateOnly: true}, {Kind: "network_stream_chunk", ID: chunk.ChunkID, Workspace: "w", Value: chunk, CreateOnly: true}}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
	return flow
}
func TestFlowStreamServiceImmutableContextAndReadReservation(t *testing.T) {
	f := serviceSetup(t)
	name, syntax, pkg, message, field := "demo.proto", "proto3", "demo", "Event", "value"
	number := int32(1)
	kind := descriptorpb.FieldDescriptorProto_TYPE_STRING
	descriptor, err := proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{{Name: &name, Syntax: &syntax, Package: &pkg, MessageType: []*descriptorpb.DescriptorProto{{Name: &message, Field: []*descriptorpb.FieldDescriptorProto{{Name: &field, Number: &number, Type: &kind}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := bilibili.ImportDescriptor(descriptor, "frozen-service-context")
	if err != nil {
		t.Fatal(err)
	}
	configuration, _ := json.Marshal(bundle)
	config := contracts.NetworkDecoderContext{ContextID: "immutable-context", WorkspaceID: "w", PluginID: f.plugin.ID, PluginVersion: f.plugin.Version, DecoderID: "flow-details", Hash: digest.Hash(configuration)}
	_, release, err := f.ev.PutStagePinned(f.ctx, "w", []evidence.StageWrite{{Kind: "network_decoder_context", Body: configuration}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		config.EvidenceID = items[0].EvidenceID
		return []store.Doc{{Kind: "network_decoder_context", ID: config.ContextID, Workspace: "w", Value: config}}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
	anyBody := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "type.googleapis.com/demo.Event")
	anyBody = protowire.AppendBytes(protowire.AppendTag(anyBody, 2, protowire.BytesType), []byte{0x0a, 6, 'f', 'r', 'o', 'z', 'e', 'n'})
	frame := protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), anyBody)
	wire, err := netplane.EncodeUnary(frame, "identity")
	if err != nil {
		t.Fatal(err)
	}
	flow := staticStreamFlow(t, f, "context-flow", wire, "")
	q := serviceQ(f, flow.FlowID)
	q.ContextID = config.ContextID
	session, err := f.s.Open(f.ctx, "w", f.p, q)
	if err != nil {
		t.Fatal(err)
	}
	revision, err := f.db.GetInWorkspace(f.ctx, "network_decoder_context", config.ContextID, "w", new(contracts.NetworkDecoderContext))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.Batch(f.ctx, []store.Doc{{Kind: "network_decoder_context", ID: config.ContextID, Workspace: "w", Expected: &revision, Delete: true}}, "network.decoder_context_deleted", config.ContextID, nil); err != nil {
		t.Fatal(err)
	}
	page, records := serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	if !page.Session.Complete || page.Session.ContextHash != digest.Hash(configuration) || !recordsContain(records, `"value":"frozen"`) {
		t.Fatal(page, records)
	}
	raw, item, release, err := f.ev.ReadOwned(f.ctx, session.InitEvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	var init struct {
		Context     json.RawMessage `json:"context"`
		ContextHash string          `json:"contextHash"`
	}
	if err = json.Unmarshal(raw, &init); err != nil {
		t.Fatal(err)
	}
	release()
	if item.Kind != "network_decode_stream_init" || digest.Hash(init.Context) != session.ContextHash || init.ContextHash != session.ContextHash {
		t.Fatal(init)
	}
	data, release, err := f.s.Read(f.ctx, "w", f.p, StreamReadRequest{SessionID: session.SessionID})
	if err != nil || len(data.Records) == 0 {
		t.Fatal(data, err)
	}
	state := f.db.EvidenceState()
	state.ReadGate.Lock()
	used := state.ReadBytes
	state.ReadGate.Unlock()
	if used == 0 {
		t.Fatal("Read released evidence copies before RPC serialization")
	}
	release()
	release()
	state.ReadGate.Lock()
	used = state.ReadBytes
	state.ReadGate.Unlock()
	if used != 0 {
		t.Fatal("read release leaked reservation", used)
	}
	serviceClosed(t, f, session.SessionID)
}
func TestFlowStreamServiceRejectsForeignPayloadHashWithoutReplacingRawFlow(t *testing.T) {
	f := serviceSetup(t)
	wire := serviceWire(t, "/fixture/owned")
	flow := staticStreamFlow(t, f, "foreign-hash", wire, digest.Hash([]byte("foreign payload")))
	session, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	page, records := serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	if page.Session.Complete || page.Session.Status != "partial" || page.Session.Error == nil || !strings.Contains(page.Session.Error.Message, "EVIDENCE_MISMATCH") {
		t.Fatal(page)
	}
	for _, record := range records {
		if len(record.SourceEvidenceIDs) != 0 || recordsContain([]StreamRecord{record}, "/fixture/owned") {
			t.Fatal("unverified source was supplied", record)
		}
	}
	var original contracts.Flow
	if _, err = f.db.GetInWorkspace(f.ctx, "flow", flow.FlowID, "w", &original); err != nil || original.ResponseSize != flow.ResponseSize || original.StreamEvidenceRefs[0] != flow.StreamEvidenceRefs[0] {
		t.Fatal(original, err)
	}
	serviceClosed(t, f, session.SessionID)
}

func TestFlowStreamServiceUnsupportedEncodingIsDurablePartial(t *testing.T) {
	f := serviceSetup(t)
	flow := staticStreamFlow(t, f, "unsupported-encoding", serviceWire(t, "/fixture/opaque"), "")
	flow.ResponseHeaders["Grpc-Encoding"] = "snappy"
	if err := f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	session, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	page, records := serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	if page.Session.Complete || page.Session.Status != "partial" || !recordsContain(records, "GRPC_COMPRESSION_UNSUPPORTED") {
		t.Fatal(page, records)
	}
	serviceClosed(t, f, session.SessionID)
}

func TestFlowStreamServiceRecoveryPreservesDurableSuccessfulEnd(t *testing.T) {
	f := serviceSetup(t)
	flow := staticStreamFlow(t, f, "known-end", serviceWire(t, "/fixture/known"), "")
	session, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	d := serviceStored(t, f, session.SessionID)
	if !d.Complete {
		t.Fatal(d)
	}
	d.State, d.ClosedAt = "open", ""
	var closure contracts.ResourceClosure
	if _, err = f.db.GetInWorkspace(f.ctx, "closure", d.ResourceID, "w", &closure); err != nil {
		t.Fatal(err)
	}
	closure.Status, closure.ProofRef = "pending", ""
	if err = f.db.Batch(f.ctx, []store.Doc{{Kind: "network_decode_stream", ID: d.SessionID, Workspace: "w", Value: d}, {Kind: "closure", ID: d.ResourceID, Workspace: "w", Value: closure}}, "fixture.crash_after_terminal_evidence", d.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	peer := NewFlowStreamService(f.db, f.ev, f.n)
	defer peer.Close(f.ctx)
	if err = peer.RecoverReadOnly(f.ctx); err != nil {
		t.Fatal(err)
	}
	recovered := serviceStored(t, f, d.SessionID)
	if !recovered.Complete || recovered.Status != "decoded" || recovered.OutputCount != d.OutputCount || recovered.State != "closed" || recovered.Error != nil {
		t.Fatal("resource recovery erased known immutable complete result", recovered)
	}
}

func TestFlowStreamServicePublicationConcurrentWithCloseOwned(t *testing.T) {
	f := serviceSetup(t)
	wire := serviceWire(t, "/fixture/publication-race")
	flow := contracts.Flow{FlowID: "publish-close-race", SessionID: "source", BindingID: "binding", DeviceID: "fixture", Method: "POST", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", Status: 200, Lifecycle: "open", SourceLevel: "L2", At: store.Now(), Generation: "1", RequestComplete: true, RequestSize: "0", ResponseHeaders: map[string]string{"Content-Type": "application/grpc+proto"}}
	if err := f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	// Real immutable source stages feed the installed binary. Each chunk then
	// causes a real independent output publication, not an assignment-only mock.
	for batch := 0; batch < 8; batch++ {
		writes := make([]evidence.StageWrite, contracts.MaxEvidenceStageWrites)
		for i := range writes {
			writes[i] = evidence.StageWrite{Kind: "network_stream_body", Body: wire}
		}
		_, release, err := f.ev.PutStagePinned(f.ctx, "w", writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			docs := []store.Doc{}
			for _, item := range items {
				sequence := int64(len(flow.StreamEvidenceRefs) + 1)
				chunk := contracts.NetworkStreamChunk{ChunkID: store.ID("chunk"), FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, At: store.Now(), Sequence: strconv.FormatInt(sequence, 10), Kind: "body", Direction: "response", Offset: strconv.FormatInt((sequence-1)*int64(len(wire)), 10), EvidenceID: item.EvidenceID, Hash: item.Hash, Size: item.Size}
				flow.StreamEvidenceRefs = append(flow.StreamEvidenceRefs, item.EvidenceID)
				docs = append(docs, store.Doc{Kind: "network_stream_chunk", ID: chunk.ChunkID, Workspace: "w", Value: chunk, CreateOnly: true})
			}
			flow.StreamChunkCount = int64(len(flow.StreamEvidenceRefs))
			docs = append(docs, store.Doc{Kind: "flow", ID: flow.FlowID, Workspace: "w", Value: flow})
			return docs, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	session, err := f.s.Open(f.ctx, "w", f.p, serviceQ(f, flow.FlowID))
	if err != nil {
		t.Fatal(err)
	}
	// Publication's durable event wakes this reader before the producer has to
	// resume and replace its private state; no sleep controls the interleaving.
	serviceAwait(t, f, func() bool { return serviceStored(t, f, session.SessionID).OutputCount >= 3 })
	start := make(chan struct{})
	results := make(chan error, 32)
	for range 32 {
		go func() { <-start; results <- f.s.CloseOwned(f.ctx, f.p.ID) }()
	}
	close(start)
	for range 32 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	final := serviceStored(t, f, session.SessionID)
	if final.State != "closed" || final.Status != "partial" || final.OutputCount < 3 || final.Complete {
		t.Fatal(final)
	}
	serviceClosed(t, f, session.SessionID)
	t.Logf("real installed output publications=%d; 32 concurrent owner closures drained without mutating fixed locator", final.OutputCount)
}
