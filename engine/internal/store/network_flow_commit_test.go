package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestInitialNetworkFlowAcceptsHostProxySourceWithoutDevice(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := "workspace_host_proxy"
	flow := contracts.Flow{
		FlowID: "flow_host_proxy", SessionID: "session_host_proxy", Generation: "1",
		BindingID: "binding_host_proxy", Method: "CONNECT", URL: "example.test:443",
		SourceLevel: "L2", At: Now(), Protocol: "HTTP/1.1", Lifecycle: "open", Incomplete: true,
	}
	source := NetworkFlowSource{
		FlowID: flow.FlowID, WorkspaceID: workspace, BindingID: flow.BindingID, SessionID: flow.SessionID,
		RulesGeneration: flow.Generation, OwnerScope: "manual", OwnerID: flow.SessionID,
		SourceID: "ingress_host_proxy", SourceBindingID: flow.BindingID, SourceRulesGeneration: flow.Generation,
		GrantHash: "grant_host_proxy", SourceKind: NetworkSourceIngress,
	}

	tx, err := db.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	txn := db.beginClosures()
	defer txn.done()
	receipt, err := db.writeInitialNetworkFlow(ctx, tx, txn, workspace, InitialNetworkFlow{Flow: flow, Source: &source})
	if err != nil {
		t.Fatalf("initial host-proxy flow: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	txn.commit()
	if receipt.Flow.FlowID != flow.FlowID || receipt.FirstPublicationSeq == 0 {
		t.Fatalf("receipt = %#v", receipt)
	}
	var storedFlow contracts.Flow
	if _, err := db.GetInWorkspace(ctx, "flow", flow.FlowID, workspace, &storedFlow); err != nil {
		t.Fatal(err)
	}
	if storedFlow.DeviceID != "" || storedFlow.BindingID != flow.BindingID {
		t.Fatalf("stored flow = %#v", storedFlow)
	}
	var storedSource NetworkFlowSource
	if _, err := db.GetInWorkspace(ctx, "network_flow_source", flow.FlowID, workspace, &storedSource); err != nil {
		t.Fatal(err)
	}
	if storedSource.DeviceID != "" || storedSource.SourceID != source.SourceID {
		t.Fatalf("stored source = %#v", storedSource)
	}
}

func TestGetNetworkFlowSourceAcceptsHostProxySourceWithoutDevice(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := "workspace_host_proxy_read"
	flow := contracts.Flow{
		FlowID: "flow_host_proxy_read", SessionID: "session_host_proxy_read", Generation: "1",
		BindingID: "binding_host_proxy_read", Method: "CONNECT", URL: "example.test:443",
		SourceLevel: "L2", At: Now(), Protocol: "HTTP/1.1", Lifecycle: "open", Incomplete: true,
	}
	source := NetworkFlowSource{
		FlowID: flow.FlowID, WorkspaceID: workspace, BindingID: flow.BindingID, SessionID: flow.SessionID,
		RulesGeneration: flow.Generation, OwnerScope: "manual", OwnerID: flow.SessionID,
		SourceID: "ingress_host_proxy_read", SourceBindingID: flow.BindingID, SourceRulesGeneration: flow.Generation,
		GrantHash: "grant_host_proxy_read", SourceKind: NetworkSourceIngress,
	}

	tx, err := db.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	txn := db.beginClosures()
	defer txn.done()
	if _, err := db.writeInitialNetworkFlow(ctx, tx, txn, workspace, InitialNetworkFlow{Flow: flow, Source: &source}); err != nil {
		t.Fatalf("initial host-proxy flow: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	txn.commit()

	stored, err := db.GetNetworkFlowSource(ctx, workspace, flow.FlowID)
	if err != nil {
		t.Fatalf("get host-proxy flow source: %v", err)
	}
	if stored.DeviceID != "" || stored.SourceID != source.SourceID || stored.SourceKind != NetworkSourceIngress {
		t.Fatalf("stored source = %#v", stored)
	}
}
