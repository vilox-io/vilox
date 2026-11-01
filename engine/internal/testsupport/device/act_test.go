package testdevice

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func actFixture(t *testing.T) (*Provider, contracts.Device) {
	t.Helper()
	p, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	d, err := p.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return p, d.Devices[0]
}

func actCommand(d contracts.Device, id string, seq int, action map[string]any, locator any) contracts.NativeCommand {
	params := map[string]any{"app": "dev.vilox.fixture", "action": action, "timeoutMs": 5000}
	if locator != nil {
		params["target"] = map[string]any{"selector": locator}
	}
	return contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: id, SessionID: d.SessionID, Sequence: strconv.Itoa(seq), Operation: "act", Params: params}
}

func executeFixtureAct(t *testing.T, p *Provider, d contracts.Device, command contracts.NativeCommand) contracts.NativeExecutionReply {
	t.Helper()
	r, err := p.Execute(context.Background(), d, command)
	if err != nil || r.Act == nil {
		t.Fatal(r, err)
	}
	if err := contracts.Validate("NativeActResult", *r.Act); err != nil {
		t.Fatal("invalid fixture Act result", r, err)
	}
	return r
}

func fixtureValue(t *testing.T, p *Provider, d contracts.Device, id string) string {
	t.Helper()
	o, err := p.Observe(context.Background(), d, contracts.ObserveTree, providers.CaptureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range o.Tree {
		if node.ID == id {
			return node.Text
		}
	}
	t.Fatal("fixture node absent", id)
	return ""
}

func TestActCapabilitiesDescribeOnlyIsolatedStateMachine(t *testing.T) {
	p, d := actFixture(t)
	c := d.Capabilities["act"]
	if c.Status != "available" || c.ProtocolVersion != contracts.NativeProtocolVersion || c.CertaintyMode != "native_rpc" || c.ActSupport == nil || !slices.Contains(c.ActSupport.SelectorOperators, "identity") {
		t.Fatal(c)
	}
	for _, unsupported := range []string{"swipe", "drag", "pinch", "setChecked"} {
		if slices.Contains(c.ActSupport.Actions, unsupported) {
			t.Fatal("fixture advertised a missing state machine", unsupported)
		}
	}
	command := actCommand(d, "unsupported", 1, map[string]any{"kind": "swipe", "direction": "up"}, map[string]any{"id": "login"})
	_, err := p.Execute(context.Background(), d, command)
	var transport *providers.TransportError
	if !errors.As(err, &transport) || transport.Written || len(p.Commands()) != 0 {
		t.Fatal("unsupported action entered fixture input lane", err, p.Commands())
	}
}

func TestActSharesObservedValuesAndRetainsExactCommand(t *testing.T) {
	p, d := actFixture(t)
	command := actCommand(d, "replace", 1, map[string]any{"kind": "type", "mode": "replace", "text": "9007199254740993"}, map[string]any{"id": "username"})
	r := executeFixtureAct(t, p, d, command)
	if r.Status != "completed" || r.Act.Effect != "applied" || fixtureValue(t, p, d, "username") != "9007199254740993" {
		t.Fatal(r)
	}
	if commands := p.Commands(); len(commands) != 1 || !reflect.DeepEqual(commands[0], command) || commands[0].Observation.CaptureSeq != "" {
		t.Fatal("Act was projected into a fictional legacy command", commands)
	}
	executeFixtureAct(t, p, d, actCommand(d, "append", 2, map[string]any{"kind": "type", "mode": "append", "text": "界"}, map[string]any{"id": "username"}))
	executeFixtureAct(t, p, d, actCommand(d, "backspace", 3, map[string]any{"kind": "key", "key": "Backspace"}, nil))
	if fixtureValue(t, p, d, "username") != "9007199254740993" {
		t.Fatal("append/key did not use the same Unicode value state")
	}
	executeFixtureAct(t, p, d, actCommand(d, "clear", 4, map[string]any{"kind": "type", "mode": "replace", "text": ""}, map[string]any{"id": "username"}))
	if fixtureValue(t, p, d, "username") != "" {
		t.Fatal("explicit empty replacement was discarded")
	}
}

func TestActRejectsInvalidRequestAndWrongForegroundBeforeEffect(t *testing.T) {
	p, d := actFixture(t)
	command := actCommand(d, "invalid", 1, map[string]any{"kind": "type", "text": "bad"}, map[string]any{"id": "username"})
	if _, err := p.Execute(context.Background(), d, command); err == nil || len(p.Commands()) != 0 {
		t.Fatal("invalid mode entered input lane", err, p.Commands())
	}
	command = actCommand(d, "foreign", 1, map[string]any{"kind": "type", "text": "bad", "mode": "replace"}, map[string]any{"id": "username"})
	command.Params["app"] = "dev.vilox.other"
	r := executeFixtureAct(t, p, d, command)
	if r.Act.Effect != "not_applied" || r.Act.Failure != "APP_NOT_FOREGROUND" || fixtureValue(t, p, d, "username") != "" {
		t.Fatal(r)
	}
}

func TestActPointerVariantsKeepAuthoredKindAndDuration(t *testing.T) {
	for _, action := range []map[string]any{{"kind": "tap"}, {"kind": "longPress"}, {"kind": "longPress", "durationMs": 1200}, {"kind": "doubleTap"}} {
		t.Run(action["kind"].(string)+strconv.Itoa(len(action)), func(t *testing.T) {
			p, d := actFixture(t)
			command := actCommand(d, "pointer", 1, action, map[string]any{"id": "username"})
			r := executeFixtureAct(t, p, d, command)
			if r.Act.Effect != "applied" || r.Act.Failure != "" || r.Act.Target.NodeRef != "username" || !reflect.DeepEqual(p.Commands()[0], command) {
				t.Fatal(r, p.Commands())
			}
		})
	}
}

func TestActAndLegacyCommandsShareOneSequenceAndExecutionSlot(t *testing.T) {
	p, d := actFixture(t)
	legacy := contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: "legacy-key", SessionID: d.SessionID, Sequence: "1", Operation: "key", Params: map[string]any{"key": "Enter"}, Observation: contracts.NativeCaptureRef{CaptureSeq: "captured", AppContext: "dev.vilox.fixture"}}
	if reply, err := p.Execute(context.Background(), d, legacy); err != nil || reply.Status != "completed" {
		t.Fatal(reply, err)
	}
	command := actCommand(d, "act", 1, map[string]any{"kind": "tap"}, map[string]any{"id": "login"})
	r := executeFixtureAct(t, p, d, command)
	if r.Act.Failure != "SEQUENCE_CONSUMED" || len(p.Commands()) != 1 {
		t.Fatal(r, p.Commands())
	}
	command.Sequence = "2"
	executeFixtureAct(t, p, d, command)
	if commands := p.Commands(); len(commands) != 2 || !reflect.DeepEqual(commands[0], legacy) || !reflect.DeepEqual(commands[1], command) {
		t.Fatal("legacy key binding or Act identity changed", commands)
	}
	query, err := p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: legacy.RequestID})
	if err != nil || query.Status != "unknown" {
		t.Fatal("idle status fabricated a legacy Act receipt", query, err)
	}
}

func TestActResolveFailuresArePreEffectAndUseSharedUnknownSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		locator       any
	}{
		{"absent", "TARGET_NOT_FOUND", map[string]any{"id": "absent"}},
		{"multiple", "AMBIGUOUS", map[string]any{"editable": true}},
		{"unknown-negative", "TARGET_FACT_UNAVAILABLE", map[string]any{"kind": "filter", "locator": map[string]any{"id": "password"}, "hasNotText": "secret"}},
		{"not-editable", "TARGET_NOT_EDITABLE", map[string]any{"id": "login"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, d := actFixture(t)
			r := executeFixtureAct(t, p, d, actCommand(d, tc.name, 1, map[string]any{"kind": "type", "mode": "replace", "text": "bad"}, tc.locator))
			if r.Act.Effect != "not_applied" || r.Act.Failure != tc.failure || r.Status != "rejected" || fixtureValue(t, p, d, "username") != "" {
				t.Fatal(r)
			}
		})
	}
}

func TestActFinishedQueryAndDuplicateNeverReplayOrReturnAliasedResults(t *testing.T) {
	p, d := actFixture(t)
	command := actCommand(d, "once", 1, map[string]any{"kind": "type", "mode": "append", "text": "once"}, map[string]any{"id": "username"})
	command.Params["capture"] = "afterTreeDiff"
	first := executeFixtureAct(t, p, d, command)
	original := cloneAct(*first.Act)
	first.Act.Target.Bounds[0], first.Act.After.TreeDiff[0].Bounds[0] = 999, 999
	again := executeFixtureAct(t, p, d, command)
	q, err := p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: command.RequestID})
	if err != nil || q.Status != "finished" || !reflect.DeepEqual(q.Result, original) || !reflect.DeepEqual(*again.Act, original) || len(p.Commands()) != 1 || fixtureValue(t, p, d, "username") != "once" {
		t.Fatal(q, again, err, p.Commands())
	}
	command.Params["action"].(map[string]any)["text"] = "different"
	if _, err := p.Execute(context.Background(), d, command); err == nil || len(p.Commands()) != 1 {
		t.Fatal("same action ID accepted another payload", err, p.Commands())
	}
}

func TestActRunningQueryWaitAndBusyDoNotDispatchAgain(t *testing.T) {
	p, d := actFixture(t)
	if err := p.SetInputDelay("slow", time.Second); err != nil {
		t.Fatal(err)
	}
	command := actCommand(d, "slow", 1, map[string]any{"kind": "type", "mode": "append", "text": "x"}, map[string]any{"id": "username"})
	done := make(chan error, 1)
	go func() { _, err := p.Execute(context.Background(), d, command); done <- err }()
	// A bounded query synchronizes with actual admission rather than a sleep.
	for deadline := time.Now().Add(time.Second); len(p.Commands()) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("Act never entered its fixture lane")
		}
		time.Sleep(time.Millisecond)
	}
	query := contracts.NativeActQuery{SessionID: d.SessionID, ActionID: "slow", WaitMs: 1}
	running, err := p.QueryAct(context.Background(), d, query)
	if err != nil || running.Status != "running" || contracts.Validate("NativeActQueryResult", running) != nil {
		t.Fatal(running, err)
	}
	busy := executeFixtureAct(t, p, d, actCommand(d, "busy", 2, map[string]any{"kind": "tap"}, map[string]any{"id": "login"}))
	if busy.Act.Failure != "SESSION_BUSY" {
		t.Fatal(busy)
	}
	again := executeFixtureAct(t, p, d, command)
	query.WaitMs = 1000
	finished, err := p.QueryAct(context.Background(), d, query)
	if err != nil || finished.Status != "finished" || !reflect.DeepEqual(finished.Result, *again.Act) || <-done != nil || len(p.Commands()) != 1 || fixtureValue(t, p, d, "username") != "x" {
		t.Fatal(finished, err, p.Commands())
	}
	// Busy rejection did not consume a sequence or input.
	executeFixtureAct(t, p, d, actCommand(d, "next", 2, map[string]any{"kind": "tap"}, map[string]any{"id": "login"}))
}

func TestActCancellationTimeoutStopAndUnknownRemainDistinct(t *testing.T) {
	for _, mode := range []string{"cancel", "timeout", "stop", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			p, d := actFixture(t)
			if err := p.SetDefaultInputDelay(50 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			command := actCommand(d, mode, 1, map[string]any{"kind": "type", "mode": "replace", "text": "unsafe"}, map[string]any{"id": "username"})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "timeout" {
				command.Params["timeoutMs"] = 5
			}
			if mode == "disconnect" {
				if err := p.SetInputFault(mode, "disconnect"); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan struct{})
			go func() { p.Execute(ctx, d, command); close(done) }()
			for deadline := time.Now().Add(time.Second); len(p.Commands()) == 0; {
				if time.Now().After(deadline) {
					t.Fatal("fixture did not admit Act")
				}
				time.Sleep(time.Millisecond)
			}
			if mode == "cancel" {
				cancel()
			}
			if mode == "stop" {
				if _, err := p.StopSession(context.Background(), d); err != nil {
					t.Fatal(err)
				}
			}
			q, err := p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: mode, WaitMs: 1000})
			<-done
			wantEffect, wantFailure := "not_applied", "CANCELLED"
			if mode == "timeout" {
				wantFailure = "TIMEOUT"
			}
			if mode == "disconnect" {
				wantEffect, wantFailure = "unknown", "INJECTION_UNCONFIRMED"
			}
			if err != nil || q.Status != "finished" || q.Result.Effect != wantEffect || q.Result.Failure != wantFailure || contracts.Validate("NativeActQueryResult", q) != nil || fixtureValue(t, p, d, "username") != "" {
				t.Fatal(q, err)
			}
			again := executeFixtureAct(t, p, d, command)
			if !reflect.DeepEqual(*again.Act, q.Result) || len(p.Commands()) != 1 {
				t.Fatal("cancelled/unknown input replayed", again, p.Commands())
			}
		})
	}
}

func TestActVerifyCannotEraseAppliedEffectOrReadProtectedValue(t *testing.T) {
	for _, tc := range []struct{ node, value, failure string }{
		{"username", "different", "VERIFY_FAILED"},
		{"password", "other-secret", "TARGET_FACT_UNAVAILABLE"},
		{"username", "actual", ""},
	} {
		t.Run(tc.node+tc.value, func(t *testing.T) {
			p, d := actFixture(t)
			command := actCommand(d, "verify", 1, map[string]any{"kind": "type", "mode": "replace", "text": "actual"}, map[string]any{"id": tc.node})
			command.Params["verify"] = map[string]any{"kind": "valueEquals", "value": tc.value}
			r := executeFixtureAct(t, p, d, command)
			if r.Act.Effect != "applied" || r.Act.Failure != tc.failure || (tc.failure != "" && (r.Status != "failed" || !r.Partial)) {
				t.Fatal(r)
			}
		})
	}
}

func TestActCaptureHasActualFixtureSequenceAndPreservesEmptyDiff(t *testing.T) {
	for _, capture := range []string{"afterScreenshot", "afterTreeDiff"} {
		t.Run(capture, func(t *testing.T) {
			p, d := actFixture(t)
			before, err := p.Observe(context.Background(), d, contracts.ObserveTree, providers.CaptureOptions{})
			if err != nil {
				t.Fatal(err)
			}
			command := actCommand(d, "capture", 1, map[string]any{"kind": "tap"}, map[string]any{"id": "login"})
			command.Params["capture"] = capture
			r := executeFixtureAct(t, p, d, command)
			if r.Act.After.CaptureSeq == before.CaptureSeq || r.Act.After.CaptureSeq != "2" || r.Act.After.AppContext != before.AppContext {
				t.Fatal(r.Act.After, before)
			}
			if capture == "afterTreeDiff" {
				if r.Act.After.TreeDiff == nil || len(r.Act.After.TreeDiff) != 0 || r.Act.After.TreeDiffTruncated {
					t.Fatal("empty diff became missing evidence", r.Act.After)
				}
			} else if body, err := base64.StdEncoding.DecodeString(r.Act.After.Screenshot); err != nil || !reflect.DeepEqual(body, fixtureScreenshot()) {
				t.Fatal("screenshot did not come from the existing fixture capture", err)
			}
		})
	}
}

func TestActPresenceVerificationUsesTargetForGoneAndUniqueAppears(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		verify        map[string]any
	}{
		{"gone-target-still-present", "VERIFY_FAILED", map[string]any{"kind": "gone", "selector": map[string]any{"id": "absent"}}},
		{"appears", "", map[string]any{"kind": "appears", "selector": map[string]any{"id": "greeting"}}},
		{"appears-multiple", "AMBIGUOUS", map[string]any{"kind": "appears", "selector": map[string]any{"editable": true}}},
		{"appears-unknown", "TARGET_FACT_UNAVAILABLE", map[string]any{"kind": "appears", "selector": map[string]any{"id": "password", "text": "secret"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, d := actFixture(t)
			command := actCommand(d, tc.name, 1, map[string]any{"kind": "tap"}, map[string]any{"id": "login"})
			command.Params["verify"] = tc.verify
			r := executeFixtureAct(t, p, d, command)
			if r.Act.Effect != "applied" || r.Act.Failure != tc.failure {
				t.Fatal(r)
			}
		})
	}
}

func TestActScrollOnlyProvesVisibleTargetsAndHonorsContainerScope(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		until, target any
	}{
		{"visible", "", map[string]any{"id": "login"}, nil},
		{"absent", "TARGET_NOT_FOUND", map[string]any{"id": "absent"}, nil},
		{"outside", "TARGET_NOT_FOUND", map[string]any{"id": "login"}, map[string]any{"id": "save"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, d := actFixture(t)
			command := actCommand(d, tc.name, 1, map[string]any{"kind": "scrollUntil", "until": tc.until, "direction": "up"}, tc.target)
			r := executeFixtureAct(t, p, d, command)
			if r.Act.Effect != "not_applied" || r.Act.Failure != tc.failure || r.Act.Target.Point != nil {
				t.Fatal("static fixture invented a swipe", r)
			}
		})
	}
}

func TestActUnknownLookupAndReplacementSessionCannotBorrowAnOldResult(t *testing.T) {
	p, d := actFixture(t)
	executeFixtureAct(t, p, d, actCommand(d, "old", 1, map[string]any{"kind": "tap"}, map[string]any{"id": "login"}))
	q, err := p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: "missing"})
	if err != nil || q.Status != "unknown" || contracts.Validate("NativeActQueryResult", q) != nil {
		t.Fatal(q, err)
	}
	if _, err := p.StopSession(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	hello, err := p.OpenSession(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: "old"}); !errors.Is(err, providers.ErrNativeControlIdentityChanged) {
		t.Fatal("old connection read replacement session", err)
	}
	d.SessionID = hello.Session.SessionID
	q, err = p.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: "old"})
	if err != nil || q.Status != "unknown" || len(p.Commands()) != 1 {
		t.Fatal("replacement inherited old effect proof", q, err)
	}
}

func TestMultiActQueryRoutesToOriginalFixtureDevice(t *testing.T) {
	m, err := NewMulti(t.TempDir(), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	discovery, _ := m.Discover(context.Background())
	first, other := discovery.Devices[0], discovery.Devices[1]
	command := actCommand(first, "one-device", 1, map[string]any{"kind": "tap"}, map[string]any{"id": "login"})
	if _, err := m.Execute(context.Background(), first, command); err != nil {
		t.Fatal(err)
	}
	for _, d := range []contracts.Device{first, other} {
		q, err := m.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: command.RequestID})
		want := "unknown"
		if d.DeviceID == first.DeviceID {
			want = "finished"
		}
		if err != nil || q.Status != want {
			t.Fatal(q, err)
		}
	}
}
