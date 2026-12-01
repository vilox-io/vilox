package evidence

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestInitialFlowDoesNotRequireSourceAssociationRow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_flow_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{
		FlowID: "flow_test", SessionID: "session_test", BindingID: "binding_test", DeviceID: "device_test",
		Generation: "1", Method: "GET", URL: "http://example.test/hello", SourceLevel: "L2",
		At: store.Now(), Protocol: "HTTP/2.0", Lifecycle: "open", Incomplete: true,
	}
	source := store.NetworkFlowSource{
		FlowID: flow.FlowID, WorkspaceID: workspace, BindingID: flow.BindingID, SessionID: flow.SessionID,
		DeviceID: flow.DeviceID, RulesGeneration: flow.Generation, OwnerScope: "manual", OwnerID: flow.SessionID,
		SourceID: "ingress_test", SourceBindingID: flow.BindingID, SourceRulesGeneration: flow.Generation,
		GrantHash: "grant_test", SourceKind: store.NetworkSourceIngress,
	}
	exchange, err := json.Marshal(contracts.NetworkExchange{Version: 1, FlowID: flow.FlowID, Request: contracts.NetworkRequestMetadata{Method: "GET", URL: flow.URL}})
	if err != nil {
		t.Fatal(err)
	}
	receipt, release, err := ev.PutNetworkFlowStartPinned(ctx, workspace, store.InitialNetworkFlow{Flow: flow, Source: &source}, exchange)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if receipt.Flow.FlowID != flow.FlowID || receipt.Flow.ExchangeRef == "" {
		t.Fatalf("receipt = %#v", receipt)
	}
	read, err := db.ReadNetworkFlow(ctx, workspace, flow.FlowID, "", 0, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if read.Summary.FlowID != flow.FlowID || read.Summary.SessionID != flow.SessionID {
		t.Fatalf("stored flow = %#v", read.Summary)
	}
	if got, err := db.GetNetworkFlowSource(ctx, workspace, flow.FlowID); err != nil || got.SourceID != source.SourceID {
		t.Fatalf("stored source = %#v, %v", got, err)
	}
}
