package api

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type manualNativeProvider struct {
	*testdevice.Provider
	reads, inputs atomic.Int32
}

func (p *manualNativeProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	p.reads.Add(1)
	c, e := p.Provider.ObserveCandidate(ctx, d, options)
	v := false
	c.KeyboardVisible = &v
	return c, e
}
func (p *manualNativeProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	p.reads.Add(1)
	c, e := p.Provider.Observe(ctx, d, projection, options)
	v := false
	c.KeyboardVisible = &v
	return c, e
}
func (p *manualNativeProvider) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.inputs.Add(1)
	return p.Provider.Execute(ctx, d, c)
}
func TestManualNativeMethodsUseOneAuthorityAndPrincipalBoundary(t *testing.T) {
	for _, kind := range []string{"desktop", "mcp", "program"} {
		t.Run(kind, func(t *testing.T) { testManualNativeMethods(t, kind) })
	}
}

func testManualNativeMethods(t *testing.T, kind string) {
	s, token := testAPI(t)
	ctx := context.Background()
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	p := &manualNativeProvider{Provider: base}
	s.Authority = authority.New(s.Store, s.Evidence, []providers.Provider{p})
	if err = s.Store.Put(ctx, "workspace", "native", "native", contracts.Workspace{WorkspaceID: "native", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"mcp": map[string]any{"device": true}, "program": map[string]any{"device": true}}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if kind == "mcp" {
		bootstrap, err := s.Auth.Client(ctx, "mcp-native", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
		if err != nil {
			t.Fatal(err)
		}
		parent, err := s.Auth.Authenticate(ctx, "Bearer "+bootstrap)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := s.Auth.DelegateMCP(ctx, parent, "native")
		if err != nil {
			t.Fatal(err)
		}
		token = grant["token"].(string)
	}
	if kind == "program" {
		parent, err := s.Auth.Operator(ctx)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := s.Auth.DelegateProgram(ctx, parent, "native", []string{"device"})
		if err != nil {
			t.Fatal(err)
		}
		token = grant["token"].(string)
	}
	principal, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := s.Authority.Acquire(ctx, "native", "fake-device", principal.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		method  string
		request map[string]any
		status  string
	}{
		{"manual.wait", map[string]any{"selector": map[string]any{"id": "login"}, "timeoutMs": 1000}, "matched"},
		{"manual.action", map[string]any{"operationId": "manual-action", "action": "tap", "selector": map[string]any{"id": "login"}, "timeoutMs": 1000}, "succeeded"},
		{"manual.scroll", map[string]any{"operationId": "manual-scroll", "selector": map[string]any{"id": "login"}, "timeoutMs": 1000}, "noop"},
		{"manual.collect", map[string]any{"operationId": "manual-collect", "rowSelector": map[string]any{"id": "row"}, "container": map[string]any{"id": "absent"}, "start": map[string]any{"id": "start"}, "end": map[string]any{"id": "end"}, "fields": map[string]any{"key": map[string]any{"attribute": "text"}}, "stableKey": "key", "timeoutMs": 1000}, "partial"},
	} {
		t.Run(call.method, func(t *testing.T) {
			// This test checks identity, settlement and duplicate admission, not
			// latency. Leave room for race instrumentation and durable evidence IO.
			call.request["timeoutMs"] = 5000
			before := p.reads.Load()
			foreign := principal
			foreign.ID = "another-client"
			req := contracts.APIRequest{Method: call.method, WorkspaceID: "native", Params: map[string]any{"holdId": hold.HoldID, "request": call.request}}
			if _, err := s.deviceOperation(ctx, foreign, req); err == nil || err.Error() != "FORBIDDEN" || p.reads.Load() != before {
				t.Fatal("foreign client read native state", err)
			}
			status, response := request(t, s, token, call.method, "native", client.RequestID(), req.Params)
			if status != 200 || response.Error.Code != "" {
				t.Fatal(status, response.Error)
			}
			raw, _ := json.Marshal(response.Result)
			var shape struct{ Status string }
			if json.Unmarshal(raw, &shape) != nil || shape.Status != call.status {
				t.Fatal(string(raw))
			}
			if call.method != "manual.wait" {
				reads := p.reads.Load()
				status, again := request(t, s, token, call.method, "native", client.RequestID(), req.Params)
				if status != 200 || again.Error.Code != "" {
					t.Fatal(status, again.Error)
				}
				next, _ := json.Marshal(again.Result)
				if string(raw) != string(next) || p.reads.Load() != reads {
					t.Fatal("manual duplicate resumed", string(next))
				}
			}
		})
	}
	commands := p.Commands()
	if p.inputs.Load() != 2 || len(commands) != 2 || commands[0].Operation != "act" || commands[1].Operation != "act" {
		t.Fatal("manual facade dispatched unexpected executor requests", p.inputs.Load(), commands)
	}
	var journal contracts.NativeOperationJournal
	if _, err = s.Store.Get(ctx, "native_operation", "manual-action", &journal); err != nil || journal.AttemptID != "" || journal.HoldID != hold.HoldID || len(journal.Outcome.InputRefs) != 1 {
		t.Fatal(journal, err)
	}
	if _, err = s.Store.Get(ctx, "native_operation", "manual-scroll", &journal); err != nil || journal.Outcome.Status != "noop" || journal.Outcome.Act == nil || journal.Outcome.Act.Effect != "not_applied" || len(journal.Outcome.InputRefs) != 1 {
		t.Fatal("an already visible scroll target must not inject an input", journal, err)
	}
}
