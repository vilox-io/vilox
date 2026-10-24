package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNetworkMockStateRPCResetIsExplicitAndIdempotent(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(s.Store)
	if err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, ev)
	t.Cleanup(func() { s.Net.Close() })
	session, err := s.Net.Open(ctx, netplane.Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "rule", Action: "mock", State: &contracts.NetworkMockStateSpec{Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "original"}}}, Exhaustion: "failClosed"}}}})
	if err != nil {
		t.Fatal(err)
	}
	pin := session.MockStates[0]
	params := map[string]any{"stateRef": pin.StateRef, "expectedGeneration": "1"}
	id := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.Repeat("s", 16))
	code, first := request(t, s, token, "network.mockState.reset", "w", id, params)
	if code != 200 || first.Error.Code != "" {
		t.Fatal(code, first)
	}
	code, repeated := request(t, s, token, "network.mockState.reset", "w", id, params)
	if code != 200 || !reflect.DeepEqual(first, repeated) {
		t.Fatal(code, first, repeated)
	}
	_, response := request(t, s, token, "network.mockState.get", "w", "", map[string]any{"stateRef": pin.StateRef})
	if response.Error.Code != "" {
		t.Fatal(response)
	}
	state := response.Result.(map[string]any)
	if state["state"].(map[string]any)["headGeneration"] != "2" || state["generation"].(map[string]any)["allocated"] != "0" {
		t.Fatal(state)
	}
	var after netplane.Session
	if _, err = s.Store.Get(ctx, "network_session", session.SessionID, &after); err != nil || after.MockStates[0] != pin || after.BindingID != session.BindingID {
		t.Fatal("reset changed binding", after, err)
	}
	_, response = request(t, s, token, "network.mockState.get", "w", "", map[string]any{"stateRef": pin.StateRef, "generation": "1"})
	if response.Error.Code != "" || response.Result.(map[string]any)["generation"].(map[string]any)["generation"] != "1" {
		t.Fatal(response)
	}
}
