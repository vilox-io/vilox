package netplane

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestRecoveryPreservesRetiredHistoryAndUncertainSessionObligations(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := New(db, nil)
	defer n.Close()
	docs := []store.Doc{}
	for _, state := range []string{"active", "paused", "ended"} {
		session := contracts.NetworkSession{SessionID: state, WorkspaceID: "w", State: state, Generation: "original"}
		docs = append(docs, store.Doc{Kind: "network_session", ID: state, Workspace: "w", Value: session})
	}
	for _, state := range []string{"ready", "unknown", "", "sealed"} {
		b := contracts.Binding{BindingID: "binding-" + state, SessionID: "paused", State: state, Ready: state != "sealed", OwnerID: "original-attempt", OwnerScope: "attempt", ScopeHash: "original", Revision: "1"}
		docs = append(docs, store.Doc{Kind: "binding", ID: b.BindingID, Workspace: "w", Value: b})
	}
	for _, id := range []string{"null", "missing"} {
		b := map[string]any{"bindingId": id, "sessionId": "paused", "ready": true, "ownerId": "original-attempt", "ownerScope": "attempt"}
		if id == "null" {
			b["state"] = nil
		}
		docs = append(docs, store.Doc{Kind: "binding", ID: id, Workspace: "w", Value: b})
	}
	for _, row := range []struct{ id, workspace, session string }{{"foreign-workspace", "other", "paused"}, {"foreign-session", "w", "not-this-session"}, {"ended-binding", "w", "ended"}} {
		docs = append(docs, store.Doc{Kind: "binding", ID: row.id, Workspace: row.workspace, Value: contracts.Binding{BindingID: row.id, SessionID: row.session, State: "unknown", Ready: true}})
	}
	for _, row := range []struct{ id, workspace, lifecycle string }{{"open-w", "w", "open"}, {"open-other", "other", "open"}, {"closed", "w", "closed"}, {"interrupted", "w", "interrupted"}, {"missing-lifecycle", "w", ""}} {
		docs = append(docs, store.Doc{Kind: "flow", ID: row.id, Workspace: row.workspace, Value: contracts.Flow{FlowID: row.id, BindingID: "original-binding", Method: "GET", URL: "https://fixture.invalid/", At: store.Now(), Lifecycle: row.lifecycle}})
	}
	docs = append(docs, store.Doc{Kind: "native_operation", ID: "unknown-effect", Workspace: "w", Value: map[string]any{"effect": "unknown", "operationId": "original-input"}})
	if err := db.Batch(ctx, docs, "fixture", "network-history", nil); err != nil {
		t.Fatal(err)
	}
	untouched := []store.Doc{}
	for _, doc := range docs {
		if doc.Kind == "native_operation" || doc.ID == "ended" || doc.ID == "binding-sealed" || doc.ID == "foreign-workspace" || doc.ID == "foreign-session" || doc.ID == "ended-binding" || doc.Kind == "flow" && doc.ID != "open-w" && doc.ID != "open-other" {
			untouched = append(untouched, doc)
		}
	}
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for _, doc := range untouched {
		var actual json.RawMessage
		revision, err := db.GetInWorkspace(ctx, doc.Kind, doc.ID, doc.Workspace, &actual)
		expected, marshalErr := json.Marshal(doc.Value)
		if err != nil || marshalErr != nil || revision != 1 || !reflect.DeepEqual([]byte(actual), expected) {
			t.Fatal("recovery altered unrelated/retired/unknown source", doc.Kind, doc.ID, revision, err, marshalErr)
		}
	}
	for _, id := range []string{"active", "paused"} {
		var session contracts.NetworkSession
		revision, err := db.GetInWorkspace(ctx, "network_session", id, "w", &session)
		if err != nil || revision != 2 || session.State != "paused" || session.Generation != "original" {
			t.Fatal("paused session obligation was skipped or replaced", session, revision, err)
		}
	}
	for _, id := range []string{"binding-ready", "binding-unknown", "binding-", "null", "missing"} {
		var binding contracts.Binding
		revision, err := db.GetInWorkspace(ctx, "binding", id, "w", &binding)
		if err != nil || revision != 2 || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" {
			t.Fatal("pending binding escaped recovery", id, binding, revision, err)
		}
		var closure contracts.ResourceClosure
		resource := bindingResource(binding)
		_, err = db.GetInWorkspace(ctx, "closure", resource.ResourceID, "w", &closure)
		if err != nil || closure.Status != "closed" || closure.ProofRef != "host-restarted-transport-closed:"+id {
			t.Fatal("local producer retirement was not proved", id, closure, err)
		}
	}
	for _, row := range [][2]string{{"open-w", "w"}, {"open-other", "other"}} {
		var flow contracts.Flow
		revision, err := db.GetInWorkspace(ctx, "flow", row[0], row[1], &flow)
		if err != nil || revision != 2 || flow.Lifecycle != "interrupted" || !flow.Incomplete || flow.Error != "host_interrupted_capture" {
			t.Fatal("original open flow was not interrupted in its own scope", row, flow, revision, err)
		}
	}
	var events int
	if err := db.DB.QueryRow("SELECT count(*) FROM events").Scan(&events); err != nil || events != 5 {
		t.Fatal("recovery event semantics changed", events, err)
	}
}
