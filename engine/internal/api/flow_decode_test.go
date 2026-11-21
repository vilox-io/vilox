package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
)

type networkDecodeOutput struct {
	FlowID   string `json:"flowId"`
	Status   string `json:"status"`
	Sections []struct {
		Kind        string         `json:"kind"`
		Data        map[string]any `json:"data"`
		EvidenceIDs []string       `json:"evidenceIds"`
	} `json:"sections"`
}

func unmarshalNetworkDecodeOutput(t *testing.T, result contracts.NetworkFlowDecodeResult) networkDecodeOutput {
	t.Helper()
	var output networkDecodeOutput
	if err := json.Unmarshal([]byte(result.OutputJSON), &output); err != nil {
		t.Fatal(err)
	}
	return output
}

func businessDecoderPackage(t *testing.T) string {
	t.Helper()
	engine, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	packageDir := t.TempDir()
	for _, name := range []string{"vilox-plugin.json", "flow.schema.json", "context.schema.json", "sdk.schema.json"} {
		data, err := os.ReadFile(filepath.Join(engine, "../extensions/bilibili", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(packageDir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(packageDir, "vilox-bilibili"), "./internal/netplane/bilibili/cmd/vilox-bilibili")
	cmd.Dir = engine
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build decoder: %v %s", err, data)
	}
	return packageDir
}

func genericDecoderPackage(t *testing.T, script string) string {
	t.Helper()
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "generic-decoder", Name: "Generic decoder", Version: "1.0.0", Kind: "cli", Command: "generic-decode", Entrypoint: "decode.py", Runtime: "python3",
		Commands: []extensions.Command{{Name: "flow decode"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", SchemaPath: "output.json"}}}
	data, _ := json.Marshal(manifest)
	for path, body := range map[string][]byte{"vilox-plugin.json": data, "decode.py": []byte(script), "output.json": []byte(`{"type":"object"}`)} {
		if err := os.WriteFile(filepath.Join(source, path), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return source
}

func TestNetworkDecodeFlowRejectsPluginIdentityAndForeignEvidenceOutput(t *testing.T) {
	for _, mode := range []string{"flow", "evidence"} {
		t.Run(mode, func(t *testing.T) {
			s, token := testAPI(t)
			ctx := context.Background()
			flow := contracts.Flow{FlowID: "original", URL: "https://example.invalid/", Lifecycle: "closed"}
			if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}}); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
				t.Fatal(err)
			}
			output := map[string]any{"schemaVersion": 1, "flowId": flow.FlowID, "status": "decoded", "sections": []any{}}
			code := "PLUGIN_DECODER_FLOW_ID_MISMATCH"
			if mode == "flow" {
				output["flowId"] = "foreign"
			} else {
				output["sections"] = []any{map[string]any{"id": "one", "kind": "generic", "title": "Details", "status": "decoded", "data": map[string]any{}, "evidenceIds": []string{"ev_foreign"}}}
				code = "PLUGIN_DECODER_FOREIGN_EVIDENCE"
			}
			data, _ := json.Marshal(output)
			plugin, err := (extensions.Manager{Root: s.Store.Root}).Install(ctx, genericDecoderPackage(t, "print("+strconv.Quote(string(data))+")"), nil)
			if err != nil {
				t.Fatal(err)
			}
			_, reply := request(t, s, token, "network.decodeFlow", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": "details"})
			if reply.Error.Code != code {
				t.Fatal("foreign output escaped its boundary", reply)
			}
			if artifacts, err := s.Store.List(ctx, "network_decode", "w"); err != nil || len(artifacts) != 0 {
				t.Fatal("invalid result persisted an artifact", artifacts, err)
			}
		})
	}
}

func TestNetworkDecodeFlowCallerCancellationReapsProcessBeforeReturning(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	flow := contracts.Flow{FlowID: "cancelled", URL: "https://example.invalid/", Lifecycle: "closed"}
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	script := "import os,signal\nsignal.signal(signal.SIGTERM,signal.SIG_IGN)\nwith open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'pid'),'w') as f:f.write(str(os.getpid()))\nwhile True:signal.pause()\n"
	manager := extensions.Manager{Root: s.Store.Root}
	plugin, err := manager.Install(ctx, genericDecoderPackage(t, script), nil)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.decodeNetworkFlow(callCtx, principal, contracts.APIRequest{WorkspaceID: "w", Params: map[string]any{"flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": "details"}})
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		if data, err := os.ReadFile(filepath.Join(plugin.Directory, "pid")); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if pid == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("decoder never started")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("API did not finish caller cancellation")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("API returned while decoder still existed", err)
	}
	if artifacts, err := s.Store.List(ctx, "network_decode", "w"); err != nil || len(artifacts) != 0 {
		t.Fatal("cancelled result persisted", artifacts, err)
	}
	if err := manager.Remove(plugin.ID); err != nil {
		t.Fatal("API retained plugin lease", err)
	}
}

func TestNetworkDecodeFlowFromCapturedLoopbackNeuron(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	plugin, err := (extensions.Manager{Root: s.Store.Root}).Install(ctx, businessDecoderPackage(t), contracts.CommandNamespaces())
	if err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { _ = s.Net.Close() })
	status, reply := request(t, s, token, "network.open", "w", client.RequestID(), map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"})
	if status != 200 || reply.Error.Code != "" {
		t.Fatal(status, reply.Error)
	}
	data, _ := json.Marshal(reply.Result)
	var session contracts.NetworkSession
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatal(err)
	}
	wire, err := hex.DecodeString("5244494f00000028450a0c73616d706c652e636c69636b40818080808080801048026a0d0a046570696412053936383532")
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != string(wire) {
			t.Error("upstream did not receive the original RecordIO bytes", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	post, err := http.NewRequest(http.MethodPost, origin.URL+"/upload", strings.NewReader(string(wire)))
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Content-Type", "application/octet-stream")
	post.Header.Set("neuron-events", "sample.click")
	response, err := httpClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	var flow contracts.Flow
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		flows, err := s.Net.BindingFlows(ctx, "w", session.BindingID)
		if err != nil {
			t.Fatal(err)
		}
		if len(flows) == 1 && flows[0].Lifecycle == "closed" {
			flow = flows[0]
			break
		}
		time.Sleep(time.Millisecond)
	}
	if flow.FlowID == "" || flow.RequestBodyRef == "" {
		t.Fatal("complete captured flow missing", flow)
	}
	status, reply = request(t, s, token, "network.decodeFlow", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": "flow-details"})
	if status != 200 || reply.Error.Code != "" {
		t.Fatal(status, reply.Error)
	}
	data, _ = json.Marshal(reply.Result)
	var result contracts.NetworkFlowDecodeResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	output := unmarshalNetworkDecodeOutput(t, result)
	if output.FlowID != flow.FlowID || output.Status != "decoded" || len(output.Sections) != 1 || output.Sections[0].Kind != "neuron" || !strings.Contains(result.OutputJSON, "sample.click") || !strings.Contains(result.OutputJSON, "9007199254740993") {
		t.Fatalf("captured flow decoder result=%s", data)
	}
	if output.Sections[0].EvidenceIDs[0] != flow.RequestBodyRef {
		t.Fatal("decoder lost original captured evidence")
	}
}

func TestNetworkDecodeFlowInstalledBusinessPluginAndBoundaries(t *testing.T) {
	source := businessDecoderPackage(t)
	for _, mode := range []string{"decoded", "wrong-workspace", "foreign-payload", "disabled", "wrong-version", "stored-flow-id"} {
		t.Run(mode, func(t *testing.T) {
			s, token := testAPI(t)
			ctx := context.Background()
			for _, id := range []string{"w", "other"} {
				if err := s.Store.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Policy: map[string]any{}}); err != nil {
					t.Fatal(err)
				}
			}
			manager := extensions.Manager{Root: s.Store.Root}
			plugin, err := manager.Install(ctx, source, contracts.CommandNamespaces())
			if err != nil {
				t.Fatal(err)
			}
			body := []byte(`{"uploads":[{"creative_id":"one"},{"creative_id":"two"}]}`)
			item, err := s.Evidence.Put(ctx, "w", "request_body", body)
			if err != nil {
				t.Fatal(err)
			}
			flow := contracts.Flow{FlowID: "flow-decoder", BindingID: "binding", SessionID: "session", Generation: "1", Method: "POST", URL: "https://cm.bilibili.com/cm/api/fees/wise", SourceLevel: "L2", At: "2026-10-31", Lifecycle: "closed", RequestBodyRef: item.EvidenceID, RequestHash: item.Hash, RequestSize: item.Size}
			requestedFlowID := flow.FlowID
			if mode == "stored-flow-id" {
				flow.FlowID = "foreign-stored-flow"
			}
			if mode == "foreign-payload" {
				item.FlowID = "another-flow"
				if err := s.Store.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Store.Put(ctx, "flow", requestedFlowID, "w", flow); err != nil {
				t.Fatal(err)
			}
			if mode == "disabled" {
				if _, err := manager.Enable(plugin.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			version := plugin.Version
			if mode == "wrong-version" {
				version = "0.0.0"
			}
			workspace := "w"
			if mode == "wrong-workspace" {
				workspace = "other"
			}
			status, reply := request(t, s, token, "network.decodeFlow", workspace, client.RequestID(), map[string]any{"flowId": requestedFlowID, "pluginId": plugin.ID, "pluginVersion": version, "decoderId": "flow-details"})
			if mode != "decoded" {
				expected := map[string]string{"wrong-workspace": "NOT_FOUND", "foreign-payload": "NETWORK_DECODER_EVIDENCE_IDENTITY_MISMATCH", "disabled": "PLUGIN_DISABLED", "wrong-version": "PLUGIN_VERSION_CHANGED", "stored-flow-id": "NETWORK_DECODER_FLOW_ID_MISMATCH"}[mode]
				if reply.Error.Code != expected {
					t.Fatalf("%s accepted: status=%d result=%+v", mode, status, reply.Result)
				}
				return
			}
			if status != 200 || reply.Error.Code != "" {
				t.Fatal(status, reply.Error)
			}
			data, _ := json.Marshal(reply.Result)
			var result contracts.NetworkFlowDecodeResult
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			output := unmarshalNetworkDecodeOutput(t, result)
			if output.FlowID != flow.FlowID || output.Status != "decoded" || result.PluginID != plugin.ID || result.PluginVersion != plugin.Version || result.EvidenceID == "" || len(output.Sections) != 1 {
				t.Fatalf("decode=%s", data)
			}
			artifact, _, release, err := s.Evidence.ReadOwned(ctx, result.EvidenceID, "w")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if !strings.Contains(string(artifact), item.Hash) || !strings.Contains(string(artifact), "pluginManifestHash") || !strings.Contains(string(artifact), `"creative_id":"two"`) {
				t.Fatalf("source provenance missing: %s", artifact)
			}
			status, reply = request(t, s, token, "network.decoders", "w", client.RequestID(), map[string]any{})
			if status != 200 || reply.Error.Code != "" {
				t.Fatal(status, reply.Error)
			}
			catalog, _ := json.Marshal(reply.Result)
			if !strings.Contains(string(catalog), "flow-details") || !strings.Contains(string(catalog), "vilox-bilibili") {
				t.Fatalf("decoder not discoverable=%s", catalog)
			}
		})
	}
}
