package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

func TestDecoderContextIsExplicitImmutableAndWorkspaceBound(t *testing.T) {
	s, token := testAPI(t)
	for _, ws := range []string{"w", "other"} {
		if err := s.Store.Put(t.Context(), "workspace", ws, ws, contracts.Workspace{WorkspaceID: ws}); err != nil {
			t.Fatal(err)
		}
	}
	source := genericDecoderPackage(t, `import sys,json
q=json.load(sys.stdin)
print(json.dumps({"schemaVersion":1,"flowId":q["flow"]["flowId"],"status":"decoded","sections":[{"id":"context","kind":"json","title":"Pinned input","status":"decoded","data":q["context"]}]}))`)
	raw, err := os.ReadFile(filepath.Join(source, "vilox-plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest extensions.Manifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Decoders[0].ContextSchemaPath = "context.json"
	raw, _ = json.Marshal(manifest)
	if err = os.WriteFile(filepath.Join(source, "vilox-plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(source, "context.json"), []byte(`{"type":"object","properties":{"revision":{"type":"string"}},"required":["revision"],"additionalProperties":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := extensions.Manager{Root: s.Store.Root, Kind: "cli"}
	if _, err = manager.Install(t.Context(), source, nil); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"pluginId": manifest.ID, "pluginVersion": manifest.Version, "decoderId": "details", "configuration": map[string]any{"revision": "immutable-original"}}
	_, response := request(t, s, token, "network.decoder.context.create", "w", client.RequestID(), params)
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	raw, _ = json.Marshal(response.Result)
	var context contracts.NetworkDecoderContext
	if err = json.Unmarshal(raw, &context); err != nil {
		t.Fatal(err)
	}
	if context.Hash == "" || context.EvidenceID == "" {
		t.Fatal(context)
	}
	flow := contracts.Flow{FlowID: "original", Lifecycle: "closed", URL: "https://fixture.invalid/"}
	if err = s.Store.Put(t.Context(), "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	decode := map[string]any{"flowId": flow.FlowID, "pluginId": manifest.ID, "pluginVersion": manifest.Version, "decoderId": "details", "contextId": context.ContextID}
	_, response = request(t, s, token, "network.decodeFlow", "w", client.RequestID(), decode)
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	raw, _ = json.Marshal(response.Result)
	var result contracts.NetworkFlowDecodeResult
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	output := unmarshalNetworkDecodeOutput(t, result)
	if len(output.Sections) != 1 || output.Sections[0].Data["revision"] != "immutable-original" {
		t.Fatal(result)
	}
	body, _, release, err := s.Evidence.ReadOwned(t.Context(), result.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var proof map[string]any
	if err = json.Unmarshal(body, &proof); err != nil || proof["contextHash"] != context.Hash {
		t.Fatal(string(body), err)
	}
	delete(decode, "contextId")
	_, response = request(t, s, token, "network.decodeFlow", "w", client.RequestID(), decode)
	if response.Error.Code == "" {
		t.Fatal("context silently selected")
	}
	_, response = request(t, s, token, "network.decodeFlow", "other", client.RequestID(), map[string]any{"flowId": flow.FlowID, "pluginId": manifest.ID, "pluginVersion": manifest.Version, "decoderId": "details", "contextId": context.ContextID})
	if response.Error.Code == "" {
		t.Fatal("foreign workspace accepted")
	}
	params["configuration"] = map[string]any{"revision": 12}
	_, response = request(t, s, token, "network.decoder.context.create", "w", client.RequestID(), params)
	if response.Error.Code == "" {
		t.Fatal("invalid schema accepted")
	}
	_, response = request(t, s, token, "network.decoder.context.delete", "w", client.RequestID(), map[string]any{"contextId": context.ContextID})
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	_, _, err = s.decoderContext(t.Context(), "w", context.ContextID, manifest.ID, manifest.Version, "details")
	if err == nil {
		t.Fatal("deleted context remained selectable")
	}
}
