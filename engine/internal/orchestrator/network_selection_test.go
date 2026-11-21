package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestNetworkAdmissionValidatesExactSelectionsWithoutTakingNeighbors(t *testing.T) {
	o, _, definition, _, _ := shutdownFixture(t)
	ctx := context.Background()
	var frozen workersup.Definition
	if _, err := o.Store.Get(ctx, "definition", definition, &frozen); err != nil {
		t.Fatal(err)
	}
	open := func(workspace, device string) contracts.NetworkSession {
		t.Helper()
		s, err := o.Net.Open(ctx, netplane.Session{WorkspaceID: workspace, DeviceID: device, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := open("w", "fake-device")
	second := open("w", "fake-device")
	unassociated := open("w", "")
	wrong := open("w", "other-device")
	if err := o.Store.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	foreign := open("other", "fake-device")
	for _, selection := range []map[string]string{nil, {}, {"fake-device": first.SessionID}, {"fake-device": second.SessionID}} {
		if err := o.validateDeviceAdmission(ctx, frozen, []string{"fake-device"}, selection); err != nil {
			t.Fatal(selection, err)
		}
	}
	for _, selection := range []map[string]string{{"unselected": first.SessionID}, {"fake-device": ""}, {"fake-device": "missing"}, {"fake-device": unassociated.SessionID}, {"fake-device": wrong.SessionID}, {"fake-device": foreign.SessionID}, {"fake-device": first.SessionID, "second-target": first.SessionID}} {
		if err := o.validateDeviceAdmission(ctx, frozen, []string{"fake-device", "second-target"}, selection); err == nil || err.Error() != "NETWORK_SESSION_SELECTION_INVALID" {
			t.Fatal("invalid selection admitted", selection, err)
		}
	}
	frozen.Manifest[0].Options.Requires["wire"] = json.RawMessage(`"network"`)
	if err := o.validateDeviceAdmission(ctx, frozen, []string{"fake-device"}, nil); err != nil {
		t.Fatal("a case prerequisite blocked selection of independent work", err)
	}
	if err := o.validateDeviceAdmission(ctx, frozen, []string{"fake-device"}, map[string]string{"fake-device": second.SessionID}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []contracts.NetworkSession{first, second, unassociated, wrong, foreign} {
		var current contracts.NetworkSession
		if _, err := o.Store.Get(ctx, "network_session", s.SessionID, &current); err != nil || current.Owner.Kind != "manual" || current.Owner.RunID != "" || current.State != "active" {
			t.Fatal("admission mutated manual ownership", current, err)
		}
	}
}

func TestExplorationFreezesDefinitionThenRejectsInvalidNetworkSelection(t *testing.T) {
	o, _, _, _, _ := shutdownFixture(t)
	ctx := context.Background()
	open := func(workspace, device string) contracts.NetworkSession {
		t.Helper()
		session, err := o.Net.Open(ctx, netplane.Session{WorkspaceID: workspace, DeviceID: device, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	selected := open("w", "fake-device")
	unassociated := open("w", "")
	wrongDevice := open("w", "other-device")
	if err := o.Store.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	foreign := open("other", "fake-device")
	preparation, err := o.PrepareExploration(ctx, "w", []string{"fake-device"}, contracts.ExplorationSpec{Goal: "explore", DecisionSource: "host"})
	if err != nil {
		t.Fatal(err)
	}
	for _, selection := range []map[string]string{
		{"unselected": selected.SessionID}, {"fake-device": ""}, {"fake-device": "missing"},
		{"fake-device": unassociated.SessionID}, {"fake-device": wrongDevice.SessionID},
		{"fake-device": foreign.SessionID},
	} {
		_, err := o.Explore(ctx, "w", preparation.DefinitionHash, selection)
		if err == nil || err.Error() != "NETWORK_SESSION_SELECTION_INVALID" {
			t.Fatal(selection, err)
		}
	}
	for _, kind := range []string{"run", "attempt"} {
		rows, err := o.Store.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid selection created execution state", kind, len(rows), err)
		}
	}
	if rows, err := o.Store.List(ctx, "exploration_definition", "w"); err != nil || len(rows) != 1 {
		t.Fatal("prepared definition was not retained independently of admission", len(rows), err)
	}
}

func TestExplorationPersistsExplicitNetworkSelectionAndNeverBorrowsNeighbors(t *testing.T) {
	for _, borrow := range []bool{false, true} {
		t.Run(map[bool]string{false: "no-selection", true: "explicit-selection"}[borrow], func(t *testing.T) {
			o, _, _, _, _ := shutdownFixture(t)
			ctx := context.Background()
			open := func() contracts.NetworkSession {
				session, err := o.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "fake-device", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					t.Fatal(err)
				}
				return session
			}
			selected, neighbor := open(), open()
			var selection map[string]string
			if borrow {
				prepareManagedNetworkCapture(t, o, "fake-device")
				o.Net.Routes = proxyroute.New(o.Store, map[string]proxyroute.Adapter{"android": &managedRouteProbe{}}, "fixture", o.Net.ClaimProxyRoute, o.Net.VerifyProxyListener)
				d, err := o.Authority.Device(ctx, "fake-device")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := o.Net.PrepareProxyRoute(ctx, "w", selected.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
					t.Fatal(err)
				}
				selection = map[string]string{"fake-device": selected.SessionID}
			}
			entered, released := make(chan struct{}), make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(released) }) }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := readGoalDecision(t, r)
				close(entered)
				select {
				case <-released:
				case <-r.Context().Done():
					return
				}
				writeGoalDecision(t, w, body, "Finish goal")
			}))
			defer server.Close()
			defer release()
			gateway := model.New(o.Store, o.Evidence)
			config := model.Config{WorkspaceID: "w", ConnectionID: "primary", Protocol: "openai-decisions", Provider: "local", Endpoint: server.URL, Model: "network-selection-fixture"}
			if _, err := configureModelConnection(ctx, gateway, "w", config, "decide"); err != nil {
				t.Fatal(err)
			}
			o.SetModel(gateway)
			preparation, err := o.PrepareExploration(ctx, "w", []string{"fake-device"}, contracts.ExplorationSpec{Goal: "finish fixture"})
			if err != nil {
				t.Fatal(err)
			}
			run, err := o.Explore(ctx, "w", preparation.DefinitionHash, selection)
			if err != nil {
				t.Fatal(err)
			}
			if borrow {
				selection["fake-device"] = neighbor.SessionID
				run.NetworkSessions["fake-device"] = neighbor.SessionID
			}
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				logManagedRunPreparationFailures(t, o, run.RunID)
				t.Fatal("exploration did not reach the controlled model response")
			}
			var persisted contracts.Run
			if _, err := o.Store.GetInWorkspace(ctx, "run", run.RunID, "w", &persisted); err != nil {
				t.Fatal(err)
			}
			var definition ExplorationDefinition
			if _, err := o.Store.GetInWorkspace(ctx, "exploration_definition", run.DefinitionHash, "w", &definition); err != nil {
				t.Fatal(err)
			}
			for _, current := range []map[string]string{persisted.NetworkSessions} {
				if borrow && current["fake-device"] != selected.SessionID || !borrow && len(current) != 0 {
					t.Fatal("admitted exploration selection changed", current)
				}
			}
			for _, session := range []contracts.NetworkSession{selected, neighbor} {
				var current contracts.NetworkSession
				if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &current); err != nil {
					t.Fatal(err)
				}
				expected := ""
				if borrow && session.SessionID == selected.SessionID {
					expected = run.RunID
				}
				if current.Owner.RunID != expected || expected == "" && current.Owner.Kind != "manual" || expected != "" && current.Owner.Kind != "run" {
					t.Fatal("exploration borrowed an unselected network session", current, expected)
				}
			}
			release()
			deadline := time.After(5 * time.Second)
			for persisted.SealedAt == "" {
				wake := o.Store.Wake()
				persisted, err = o.Status(ctx, "w", run.RunID)
				if err != nil {
					t.Fatal(err)
				}
				if persisted.SealedAt != "" {
					break
				}
				select {
				case <-wake:
				case <-deadline:
					t.Fatal("exploration did not retire its selected network endpoint")
				}
			}
			if persisted.Verdict.Headline != "explored" {
				t.Fatal(persisted.Verdict)
			}
			if borrow {
				for _, id := range persisted.AttemptIDs {
					var attempt contracts.Attempt
					if _, err := o.Store.GetInWorkspace(ctx, "attempt", id, "w", &attempt); err != nil {
						t.Fatal(err)
					}
					assertManagedNetworkCaptureClosed(t, o, attempt)
				}
			}
			for _, session := range []contracts.NetworkSession{selected, neighbor} {
				var current contracts.NetworkSession
				if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &current); err != nil || current.Owner.Kind != "manual" || current.Owner.RunID != "" || current.State != "active" {
					t.Fatal("exploration did not return only its selected manual session", current, err)
				}
			}
		})
	}
}

func TestRunPersistsExplicitSelectionAndNeverBorrowsUnselectedSession(t *testing.T) {
	for _, borrow := range []bool{false, true} {
		t.Run(map[bool]string{false: "no-selection", true: "explicit-selection"}[borrow], func(t *testing.T) {
			o, _, definition, started, _ := shutdownFixture(t)
			ctx := context.Background()
			open := func() contracts.NetworkSession {
				s, err := o.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "fake-device", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			first, second := open(), open()
			var selection map[string]string
			if borrow {
				o.Net.Routes = proxyroute.New(o.Store, map[string]proxyroute.Adapter{"android": &managedRouteProbe{}}, "fixture", o.Net.ClaimProxyRoute, o.Net.VerifyProxyListener)
				d, err := o.Authority.Device(ctx, "fake-device")
				if err != nil {
					t.Fatal(err)
				}
				d.DebugTarget = "fixture"
				if _, err := o.Net.PrepareProxyRoute(ctx, "w", first.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
					t.Fatal(err)
				}
				selection = map[string]string{"fake-device": first.SessionID}
			}
			run, err := o.Start(ctx, "w", definition, []string{"fake-device"}, "regression", StartOptions{NetworkSessions: selection})
			if err != nil {
				t.Fatal(err)
			}
			if borrow {
				selection["fake-device"] = second.SessionID
				run.NetworkSessions["fake-device"] = second.SessionID
			}
			shutdownFile(t, started)
			var saved contracts.Run
			if _, err := o.Store.Get(ctx, "run", run.RunID, &saved); err != nil {
				t.Fatal("run selection not persisted", saved, err)
			}
			if !borrow && len(saved.NetworkSessions) != 0 {
				t.Fatal("absent selection gained a session", saved.NetworkSessions)
			}
			if borrow && saved.NetworkSessions["fake-device"] != first.SessionID {
				t.Fatal("caller changed admitted selection", saved.NetworkSessions)
			}
			for _, s := range []contracts.NetworkSession{first, second} {
				var current contracts.NetworkSession
				if _, err := o.Store.Get(ctx, "network_session", s.SessionID, &current); err != nil {
					t.Fatal(err)
				}
				expected := ""
				if borrow && s.SessionID == first.SessionID {
					expected = run.RunID
				}
				if current.Owner.RunID != expected || expected == "" && current.Owner.Kind != "manual" || expected != "" && current.Owner.Kind != "run" {
					t.Fatal("device-wide implicit borrow", current, expected)
				}
			}
			if _, err := o.Cancel(ctx, "w", run.RunID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
