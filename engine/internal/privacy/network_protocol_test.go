package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"reflect"
	"testing"
)

func TestNetworkPagesPreserveTypedLineageAndEvidenceButRedactBusinessValues(t *testing.T) {
	keys := NewMemoryKeys()
	if err := keys.Set("secret/network", []byte("binding-private")); err != nil {
		t.Fatal(err)
	}
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/network"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{FlowID: "flow", SessionID: "binding-private", Generation: "1", BindingID: "binding-private", URL: "https://api.test/binding-private", StreamChunkCount: 1, StreamEvidenceRefs: []string{"ev_binding-private"}}
	summary := contracts.NetworkFlowSummary{FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, Generation: "1", URLPreview: flow.URL, MethodPreview: "binding-private", RuleIDPreview: "binding-private", URLTruncated: true}
	page := pc.RedactValue(contracts.NetworkFlowPage{Flows: []contracts.NetworkFlowSummary{summary}, NextCursor: "binding-private", HighWatermark: "1"}).(map[string]any)
	if page["nextCursor"] != "binding-private" || page["highWatermark"] != "1" {
		t.Fatal("pagination controls were redacted", page)
	}
	listed := page["flows"].([]any)[0].(map[string]any)
	if listed["sessionId"] != flow.SessionID || listed["urlTruncated"] != true || listed["urlPreview"] == flow.URL || listed["methodPreview"] == summary.MethodPreview || listed["ruleIdPreview"] == summary.RuleIDPreview {
		t.Fatal("summary controls or business previews changed", listed)
	}
	actual := pc.RedactValue(flow).(map[string]any)
	if actual["sessionId"] != flow.SessionID || actual["bindingId"] != flow.BindingID || actual["generation"] != "1" || !reflect.DeepEqual(actual["streamEvidenceRefs"], flow.StreamEvidenceRefs) {
		t.Fatal("flow identity/dependency changed", actual)
	}
	if actual["url"] == flow.URL {
		t.Fatal("typed flow leaked known business secret", actual)
	}
	raw := contracts.NetworkFlowRead{FlowID: "binding-private", SessionID: "binding-private", Revision: "binding-private", Base64: "binding-private", NextCursor: "binding-private"}
	value := pc.RedactValue(raw).(map[string]any)
	if value["flowId"] != raw.FlowID || value["revision"] != raw.Revision || value["base64"] != raw.Base64 || value["nextCursor"] != raw.NextCursor {
		t.Fatal("explicit raw read wire identity or bytes changed", value)
	}
	chunk := contracts.NetworkStreamChunk{ChunkID: "chunk", SessionID: "binding-private", EvidenceID: "ev_binding-private", Hash: "binding-private"}
	stream := pc.RedactValue(contracts.NetworkStreamPage{Chunks: []contracts.NetworkStreamChunk{chunk}, NextCursor: "binding-private"}).(map[string]any)
	actual = stream["chunks"].([]any)[0].(map[string]any)
	if actual["sessionId"] != chunk.SessionID || actual["evidenceId"] != chunk.EvidenceID || actual["hash"] != chunk.Hash {
		t.Fatal("stream controls or content policy changed", actual)
	}
	snapshots := pc.RedactValue(contracts.NetworkSnapshotPage{Snapshots: []contracts.NetworkSnapshotSummary{{SessionID: "binding-private", SnapshotID: "binding-private"}}, NextCursor: "binding-private"}).(map[string]any)
	if snapshots["nextCursor"] != "binding-private" || snapshots["snapshots"].([]any)[0].(map[string]any)["sessionId"] != "binding-private" {
		t.Fatal("snapshot lineage changed", snapshots)
	}
	data := pc.RedactValue(map[string]any{"sessionId": "binding-private", "streamEvidenceRefs": []string{"ev_binding-private"}}).(map[string]any)
	if data["sessionId"] == "binding-private" || reflect.DeepEqual(data["streamEvidenceRefs"], []string{"ev_binding-private"}) {
		t.Fatal("ordinary business data gained an exemption", data)
	}
}
