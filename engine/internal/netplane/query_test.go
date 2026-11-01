package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSessionPagesRetainActualTrafficAcrossMockRevisions(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "first")
	fetch := func(s Session, want string) {
		client := proxyClient(t, s)
		defer client.CloseIdleConnections()
		response, err := client.Get("http://example.invalid/home")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != want {
			t.Fatal(string(body), err)
		}
	}
	fetch(session, "first")
	savedFlow(t, n, "w")
	next, err := n.edit(ctx, "w", session.SessionID, session.Generation, []Rule{{ID: "second", Path: "/home", Action: "mock", Status: 200, Body: "second"}}, "", workspaceRevision(t, n))
	if err != nil {
		t.Fatal(err)
	}
	fetch(next, "second")
	first, err := n.FlowPage(ctx, "w", session.SessionID, "", "", 1)
	if err != nil || len(first.Flows) != 1 || first.NextCursor == "" {
		t.Fatal(first, err)
	}
	second, err := n.FlowPage(ctx, "w", session.SessionID, "", first.NextCursor, 1)
	if err != nil || len(second.Flows) != 1 || second.NextCursor != "" {
		t.Fatal(second, err)
	}
	if first.Flows[0].BindingID != session.BindingID || second.Flows[0].BindingID != next.BindingID || first.Flows[0].Generation == second.Flows[0].Generation {
		t.Fatal("history lost lineage", first, second)
	}
	other, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "other", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.FlowPage(ctx, "w", other.SessionID, session.BindingID, "", 1); err == nil {
		t.Fatal("foreign session binding accepted")
	}
	if _, err = n.FlowPage(ctx, "w", other.SessionID, "", first.NextCursor, 1); err == nil {
		t.Fatal("foreign session cursor accepted")
	}
	if _, err = n.FlowPage(ctx, "other", session.SessionID, "", "", 1); err == nil {
		t.Fatal("foreign workspace accepted")
	}
}
func TestNetworkCursorFreezesMembershipAndLargeHistoryIsBounded(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "unused")
	header := strings.Repeat("z", 900<<10)
	docs := []store.Doc{}
	for i := 0; i < 80; i++ {
		flow := contracts.Flow{FlowID: fmt.Sprintf("history-%03d", i), SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: session.Generation, Method: "GET", URL: "http://example.invalid/", SourceLevel: "L2", At: store.Now(), Lifecycle: "closed", ResponseHeaders: map[string]string{"X-Large": header}}
		docs = append(docs, store.Doc{Kind: "flow", ID: flow.FlowID, Workspace: "w", Value: flow})
	}
	if err := n.DB.Batch(ctx, docs, "test.loaded", session.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	page, err := n.FlowPage(ctx, "w", session.SessionID, "", "", 7)
	if err != nil || page.NextCursor == "" {
		t.Fatal(page.NextCursor, err)
	}
	// Remove a future member, then insert another. SQLite rowid reuse must not
	// introduce that new traffic into the original high-water set.
	deleteRevision := int64(1)
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "flow", ID: "history-079", Workspace: "w", Delete: true, Expected: &deleteRevision}, {Kind: "flow", ID: "new-after-page", Workspace: "w", Value: contracts.Flow{FlowID: "new-after-page", SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: session.Generation, Method: "GET", URL: "http://new.invalid/", SourceLevel: "L2", At: store.Now(), Lifecycle: "closed"}}}, "test.changed", session.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	bytes := 0
	for {
		encoded, err := json.Marshal(page)
		if err != nil || len(encoded) > contracts.MaxNetworkPageBytes {
			t.Fatal("unbounded RPC page", len(encoded), err)
		}
		bytes += len(encoded)
		for _, flow := range page.Flows {
			if seen[flow.FlowID] || flow.FlowID == "new-after-page" {
				t.Fatal("page duplicated or admitted later traffic", flow.FlowID)
			}
			seen[flow.FlowID] = true
		}
		if page.NextCursor == "" {
			break
		}
		page, err = n.FlowPage(ctx, "w", session.SessionID, "", page.NextCursor, 7)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 79 || bytes > 1<<20 || len(header)*79 <= 64<<20 {
		t.Fatal("large persisted history did not stay a bounded summary", len(seen), bytes)
	}
	snapshot, err := n.CaptureSnapshot(ctx, "w", session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	summaries, err := n.SnapshotPage(ctx, "w", session.SessionID, "", 100)
	if err != nil || len(summaries.Snapshots) != 1 || summaries.Snapshots[0].FlowCount != 80 {
		t.Fatal(summaries, err)
	}
	raw, _ := json.Marshal(summaries)
	if strings.Contains(string(raw), "X-Large") || len(raw) > 4096 {
		t.Fatal("snapshot list leaked whole member data")
	}
	total := 0
	cursor := ""
	for {
		members, err := n.SnapshotFlowPage(ctx, "w", snapshot.SnapshotID, cursor, 100)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(members)
		if len(encoded) > contracts.MaxNetworkPageBytes {
			t.Fatal("unbounded snapshot page")
		}
		total += len(members.Flows)
		cursor = members.NextCursor
		if cursor == "" {
			break
		}
	}
	if total != 80 {
		t.Fatal(total)
	}
}

func TestFlowMetadataReadIsBoundedOriginalAndRevisionPinned(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "unused")
	flow := contracts.Flow{FlowID: "large-single", SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: session.Generation, Method: strings.Repeat("X", 300), URL: "http://example.invalid/" + strings.Repeat("a", 2200), RuleID: strings.Repeat("R", 300), SourceLevel: "L2", At: store.Now(), Lifecycle: "closed", ResponseHeaders: map[string]string{"Large": strings.Repeat("z", 65<<20)}}
	original, err := json.Marshal(flow)
	if err != nil {
		t.Fatal(err)
	}
	if len(original) <= contracts.RPCResponseBytes || len(original) > contracts.MaxNetworkMetadataBytes {
		t.Fatal("test did not exceed RPC limit", len(original))
	}
	if err = n.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	adjacent := flow
	adjacent.FlowID = "small-adjacent"
	adjacent.ResponseHeaders = nil
	if err = n.DB.Put(ctx, "flow", adjacent.FlowID, "w", adjacent); err != nil {
		t.Fatal(err)
	}
	page, err := n.FlowPage(ctx, "w", session.SessionID, "", "", 100)
	if err != nil || len(page.Flows) != 2 {
		t.Fatal("single large metadata blocked session", page, err)
	}
	raw, _ := json.Marshal(page)
	if len(raw) > 16384 || bytes.Contains(raw, []byte("Large")) || !page.Flows[0].URLTruncated {
		t.Fatal("summary read whole metadata", len(raw))
	}
	expected := sha256.Sum256(original)
	hash := sha256.New()
	cursor := ""
	offset := 0
	var first contracts.NetworkFlowRead
	for {
		chunk, err := n.FlowRead(ctx, "w", flow.FlowID, "", cursor)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(chunk)
		if len(encoded) > 400000 {
			t.Fatal("unbounded raw chunk", len(encoded))
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Base64)
		if err != nil || len(data) > contracts.NetworkMetadataChunkBytes {
			t.Fatal(len(data), err)
		}
		if chunk.Offset != fmt.Sprint(offset) || chunk.Total != fmt.Sprint(len(original)) || chunk.SourceKind != "flow" || chunk.SourceID != flow.FlowID || chunk.Generation != flow.Generation {
			t.Fatal("chunk source changed", chunk.Offset)
		}
		hash.Write(data)
		offset += len(data)
		if cursor == "" {
			first = chunk
		}
		cursor = chunk.NextCursor
		if cursor == "" {
			break
		}
	}
	if offset != len(original) || !bytes.Equal(hash.Sum(nil), expected[:]) {
		t.Fatal("saved metadata changed")
	}
	if _, err = n.FlowRead(ctx, "other", flow.FlowID, "", ""); err == nil {
		t.Fatal("foreign workspace read")
	}
	if _, err = n.FlowRead(ctx, "w", adjacent.FlowID, "", first.NextCursor); err == nil {
		t.Fatal("foreign source cursor read")
	}
	// The same giant accepted metadata must survive a real frozen snapshot,
	// whose subsequent chunks are slices of its signed canonical member span.
	snapshot, err := n.CaptureSnapshot(ctx, "w", session.SessionID)
	if err != nil {
		t.Fatal("large Flow blocked snapshot", err)
	}
	frozenHash := sha256.New()
	frozenOffset := 0
	frozenCursor := ""
	var frozenFirst contracts.NetworkFlowRead
	for {
		chunk, err := n.FlowRead(ctx, "w", flow.FlowID, snapshot.SnapshotID, frozenCursor)
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Base64)
		if err != nil || len(data) > contracts.NetworkMetadataChunkBytes || chunk.Offset != fmt.Sprint(frozenOffset) {
			t.Fatal("snapshot span chunk changed", err)
		}
		frozenHash.Write(data)
		frozenOffset += len(data)
		if frozenCursor == "" {
			frozenFirst = chunk
		}
		frozenCursor = chunk.NextCursor
		if frozenCursor == "" {
			break
		}
	}
	if frozenOffset != len(original) || !bytes.Equal(frozenHash.Sum(nil), expected[:]) {
		t.Fatal("snapshot member bytes changed")
	}
	if _, err = n.FlowRead(ctx, "w", flow.FlowID, "", frozenFirst.NextCursor); err == nil {
		t.Fatal("snapshot cursor became live")
	}
	// A signed capability cannot be modified, borrowed across Netplane owners,
	// or used after a snapshot source revision changes.
	parts := strings.Split(first.NextCursor, ".")
	var forged flowReadCursor
	body, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if err = json.Unmarshal(body, &forged); err != nil {
		t.Fatal(err)
	}
	forged.Offset++
	body, _ = json.Marshal(forged)
	tampered := base64.RawURLEncoding.EncodeToString(body) + "." + parts[1]
	if _, err = n.FlowRead(ctx, "w", flow.FlowID, "", tampered); err == nil {
		t.Fatal("forged cursor accepted")
	}
	restarted := New(n.DB, n.Evidence)
	if _, err = restarted.FlowRead(ctx, "w", flow.FlowID, "", first.NextCursor); err == nil {
		t.Fatal("old process cursor accepted")
	}
	if err = n.DB.Put(ctx, "manual_network_snapshot", snapshot.SnapshotID, "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = n.FlowRead(ctx, "w", flow.FlowID, snapshot.SnapshotID, frozenFirst.NextCursor); err == nil || err.Error() != "NETWORK_FLOW_SOURCE_CHANGED" {
		t.Fatal("snapshot revision spliced", err)
	}

	flow.ResponseHeaders = map[string]string{"replacement": "new"}
	if err = n.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	if _, err = n.FlowRead(ctx, "w", flow.FlowID, "", first.NextCursor); err == nil || err.Error() != "NETWORK_FLOW_SOURCE_CHANGED" {
		t.Fatal("spliced changed source", err)
	}
}

func TestSnapshotMetadataAndStreamNeverFallBackToLaterLiveData(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "unused")
	flow := contracts.Flow{FlowID: "frozen-flow", SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: session.Generation, Method: "GET", URL: "http://frozen.invalid/", SourceLevel: "L2", At: store.Now(), Lifecycle: "open", StreamEvidenceRefs: []string{"ev-before"}, StreamChunkCount: 1}
	if err := n.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	add := func(id string, seq int64) {
		t.Helper()
		chunk := contracts.NetworkStreamChunk{ChunkID: id, FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, EvidenceID: "ev-" + id, Sequence: fmt.Sprint(seq), Kind: "body", Direction: "response", Offset: "0", Size: "1", Hash: strings.Repeat("a", 64), At: store.Now()}
		if err := n.DB.Put(ctx, "network_stream_chunk", id, "w", chunk); err != nil {
			t.Fatal(err)
		}
	}
	add("before", 1)
	snapshot, err := n.CaptureSnapshot(ctx, "w", session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	flow.Lifecycle = "closed"
	flow.URL = "http://later.invalid/"
	flow.StreamEvidenceRefs = append(flow.StreamEvidenceRefs, "ev-later")
	flow.StreamChunkCount = 2
	if err = n.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	add("later", 2)
	frozen, err := n.StreamPage(ctx, "w", flow.FlowID, snapshot.SnapshotID, "", 100)
	if err != nil || frozen.Lifecycle != "open" || len(frozen.Chunks) != 1 || frozen.Chunks[0].ChunkID != "before" {
		t.Fatal("snapshot admitted later stream", frozen, err)
	}
	live, err := n.StreamPage(ctx, "w", flow.FlowID, "", "", 100)
	if err != nil || len(live.Chunks) != 2 || live.Lifecycle != "closed" {
		t.Fatal(live, err)
	}
	raw, err := n.FlowRead(ctx, "w", flow.FlowID, snapshot.SnapshotID, "")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := base64.StdEncoding.DecodeString(raw.Base64)
	if raw.SourceKind != "snapshot" || raw.SourceID != snapshot.SnapshotID || bytes.Contains(data, []byte("later")) {
		t.Fatal("snapshot read live metadata", string(data))
	}
	if _, err = n.FlowRead(ctx, "w", "absent", snapshot.SnapshotID, ""); err == nil {
		t.Fatal("missing member admitted")
	}
	if _, err = n.StreamPage(ctx, "other", flow.FlowID, snapshot.SnapshotID, "", 100); err == nil {
		t.Fatal("foreign snapshot read")
	}
}

func TestSnapshotRawSpanPreservesEscapesAndRejectsDuplicateMembers(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "unused")
	flow := contracts.Flow{FlowID: "unique-span", SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: session.Generation, Method: "GET", URL: "https://example.invalid/<>&?q=世界", SourceLevel: "L2", At: store.Now(), Lifecycle: "closed", ResponseHeaders: map[string]string{"Escapes": "<>&世界\"\\\n" + strings.Repeat("z", 300000)}}
	if err := n.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	snapshot, err := n.CaptureSnapshot(ctx, "w", session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(snapshot.Flows[0])
	var read []byte
	cursor := ""
	for {
		chunk, err := n.FlowRead(ctx, "w", flow.FlowID, snapshot.SnapshotID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		part, _ := base64.StdEncoding.DecodeString(chunk.Base64)
		read = append(read, part...)
		cursor = chunk.NextCursor
		if cursor == "" {
			break
		}
	}
	if !bytes.Equal(original, read) {
		t.Fatal("escaped snapshot member span was not original JSON")
	}
	snapshot.Flows = append(snapshot.Flows, snapshot.Flows[0])
	if err = n.DB.Put(ctx, "manual_network_snapshot", snapshot.SnapshotID, "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = n.FlowRead(ctx, "w", flow.FlowID, snapshot.SnapshotID, ""); err == nil || err.Error() != "NETWORK_SNAPSHOT_MEMBER_NOT_UNIQUE" {
		t.Fatal("duplicate frozen member accepted", err)
	}
}

func TestSnapshotBorrowKeepsFrozenManualBindingAndDistinctGenerationSemantics(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "manual")
	fetchAddress := session.Address
	fetch := func(want string) {
		t.Helper()
		client := proxyClient(t, Session{Address: fetchAddress})
		defer client.CloseIdleConnections()
		response, err := client.Get("http://example.invalid/home")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != want {
			t.Fatal(string(body), err)
		}
	}
	fetch("manual")
	savedFlow(t, n, "w")
	admitted, err := n.Borrow(ctx, "w", session.SessionID, session.DeviceID, "run-owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := n.ActivateRun(ctx, "w", session.DeviceID, "run-owner", admitted, "attempt-generation", endpointTestClient(), "", []Rule{{ID: "run", Path: "/home", Action: "mock", Status: 200, Body: "run"}}, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	fetchAddress = runAddress(t, n, binding)
	fetch("run")
	deadline := time.Now().Add(time.Second)
	for {
		flows, err := n.BindingFlows(ctx, "w", binding.BindingID)
		if err == nil && len(flows) == 1 && flows[0].Lifecycle == "closed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual run flow did not close", err)
		}
		time.Sleep(time.Millisecond)
	}
	snapshot, err := n.CaptureSnapshot(ctx, "w", session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	page, err := n.SnapshotFlowPage(ctx, "w", snapshot.SnapshotID, "", 100)
	if err != nil || len(page.Flows) != 1 || page.Flows[0].BindingID != session.BindingID || page.Flows[0].BindingID == binding.BindingID {
		t.Fatal("manual snapshot mixed in borrowed run", page, err)
	}
	// Snapshot.generation describes session rules, while member.generation is
	// its immutable binding revision. The reader preserves each, not an equality
	// assumption between distinct protocol fields.
	snapshot.Generation = "session-rules-revision"
	if err = n.DB.Put(ctx, "manual_network_snapshot", snapshot.SnapshotID, "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = n.SnapshotFlowPage(ctx, "w", snapshot.SnapshotID, "", 100); err != nil {
		t.Fatal(err)
	}
	member := snapshot.Flows[0]
	metadata, err := n.FlowRead(ctx, "w", member.FlowID, snapshot.SnapshotID, "")
	if err != nil || metadata.Generation != member.Generation {
		t.Fatal(metadata, err)
	}
	if _, err = n.StreamPage(ctx, "w", member.FlowID, snapshot.SnapshotID, "", 100); err != nil {
		t.Fatal(err)
	}
}
