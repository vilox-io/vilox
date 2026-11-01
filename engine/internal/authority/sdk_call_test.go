package authority

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func sdkPayload() map[string]any {
	return map[string]any{"pluginId": "fixture.plugin", "manifestHash": "manifest-sha", "sdkSessionId": "sdk-session", "tool": "set", "params": map[string]any{"value": "exact 值"}}
}
func sdkReply(command SDKCommand) SDKReply {
	return SDKReply{Written: true, Proof: SDKProof{RequestID: command.RequestID, NativeSessionID: command.NativeSessionID, PluginID: command.Payload["pluginId"].(string), ManifestHash: command.Payload["manifestHash"].(string), SDKSessionID: command.Payload["sdkSessionId"].(string), Tool: command.Payload["tool"].(string), PayloadHash: command.PayloadHash, Status: "completed", Effect: "applied"}, Result: map[string]any{"value": "exact 值"}}
}
func TestSDKCallUsesFullInputBarriersAndOriginalIdentity(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	var calls int
	var command SDKCommand
	dispatch := func(_ context.Context, c SDKCommand) (SDKReply, error) {
		calls++
		command = c
		var stored contracts.NativeInput
		if _, e := a.Store.Get(ctx, "input", c.RequestID, &stored); e != nil || stored.Settlement != "running" || stored.CertaintyMode != "app_sdk" {
			t.Fatal(stored, e)
		}
		d := capturedDevice(t, a, ctx, h.DeviceID)
		if d.ActiveInputID != c.RequestID {
			t.Fatal(d)
		}
		return sdkReply(c), nil
	}
	input, result, e := a.SDKCall(ctx, "w", h.HoldID, "", "sdk-one", "dev.vilox.fixture", sdkPayload(), dispatch)
	if e != nil || input.Settlement != "settled_ok" || input.Execution.RequestID != "" || input.Receipt.Source != "" || calls != 1 {
		t.Fatal(input, result, e, calls)
	}
	if command.NativeSessionID != input.SessionID || command.PayloadHash != input.PayloadHash {
		t.Fatal(command, input)
	}
	stored, e := a.sdkStoredResult(ctx, "w", input)
	if e != nil || !reflect.DeepEqual(stored, result) {
		t.Fatal(stored, result, e)
	}
	again, value, e := a.SDKCall(ctx, "w", h.HoldID, "", "sdk-one", "dev.vilox.fixture", sdkPayload(), dispatch)
	if e != nil || again.InputID != input.InputID || !reflect.DeepEqual(value, result) || calls != 1 {
		t.Fatal(again, value, e, calls)
	}
	changed := sdkPayload()
	changed["tool"] = "another"
	if _, _, e = a.SDKCall(ctx, "w", h.HoldID, "", "sdk-one", "dev.vilox.fixture", changed, dispatch); e == nil || calls != 1 {
		t.Fatal("changed payload replayed", e, calls)
	}
	if d := capturedDevice(t, a, ctx, h.DeviceID); d.Fenced || d.ActiveInputID != "" {
		t.Fatal(d)
	}
}
func TestSDKCallRejectsScopeAndSurvivesOrdinaryRefusal(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	var calls int
	dispatch := func(_ context.Context, c SDKCommand) (SDKReply, error) { calls++; return sdkReply(c), nil }
	if _, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "foreign", "foreign.app", sdkPayload(), dispatch); e == nil || calls != 0 || a.poisoned.Load() {
		t.Fatal(e, calls, a.poisoned.Load())
	}
	var w contracts.Workspace
	_, e := a.Store.Get(ctx, "workspace", "w", &w)
	if e != nil {
		t.Fatal(e)
	}
	w.AllowedApps = map[string][]string{"android": {"second.app"}}
	if e = a.Store.Put(ctx, "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	input, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "authorized-second", "second.app", sdkPayload(), dispatch)
	if e != nil || input.Settlement != "settled_ok" || calls != 1 {
		t.Fatal(input, e, calls)
	}
}
func TestSDKCallWriteFailuresAndCancellationNeverEnterCallback(t *testing.T) {
	for _, event := range []string{"input.updated", "input.dispatching"} {
		for _, abort := range []bool{false, true} {
			t.Run(event+map[bool]string{true: "-abort", false: "-cancel"}[abort], func(t *testing.T) {
				a, _, h := setup(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				admissionWriteHook(t, a, event, true, abort, cancel)
				var calls int
				input, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "barrier", "dev.vilox.fixture", sdkPayload(), func(_ context.Context, c SDKCommand) (SDKReply, error) { calls++; return sdkReply(c), nil })
				if e == nil || calls != 0 {
					t.Fatal(input, e, calls)
				}
				if !abort && input.Settlement != "not_sent" {
					t.Fatal("proven pre-entry cancellation became uncertain", input, e)
				}
			})
		}
	}
}
func TestSDKCallUnknownCannotBeReleasedByNativeStopOrSessionReplacement(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	var calls int
	input, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "lost-sdk", "dev.vilox.fixture", sdkPayload(), func(context.Context, SDKCommand) (SDKReply, error) {
		calls++
		return SDKReply{Written: true}, errors.New("lost reply")
	})
	if e == nil || input.Settlement != "interrupted" || a.releaseResolved(ctx, input) {
		t.Fatal(input, e)
	}
	again, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "lost-sdk", "dev.vilox.fixture", sdkPayload(), nil)
	if e == nil || again.InputID != input.InputID || calls != 1 {
		t.Fatal(again, e, calls)
	}
	d := capturedDevice(t, a, ctx, h.DeviceID)
	if !d.Fenced || d.ActiveInputID != input.InputID {
		t.Fatal(d)
	}
	if _, e = a.Stop(ctx, "w", d); e == nil {
		t.Fatal("native stop released App function")
	}
	d = capturedDevice(t, a, ctx, h.DeviceID)
	if !d.Fenced || d.ActiveInputID != input.InputID || a.releaseResolved(ctx, input) {
		t.Fatal(d)
	}
	if e = a.Release(ctx, "w", h.HoldID); e == nil {
		t.Fatal("unknown SDK hold released")
	}
	hello, e := p.OpenSession(ctx, d)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.publishSession(ctx, "w", d, hello); e == nil {
		t.Fatal("native session replacement erased external uncertainty")
	}
	if current := capturedDevice(t, a, ctx, h.DeviceID); current.SessionID != d.SessionID || !current.Fenced || current.ActiveInputID != input.InputID {
		t.Fatal(current)
	}
	if _, _, e = a.SDKCall(ctx, "w", h.HoldID, "", "new-sdk", "dev.vilox.fixture", sdkPayload(), func(context.Context, SDKCommand) (SDKReply, error) { calls++; return SDKReply{}, nil }); e == nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestSDKCallTerminalProofIdentityAndEffect(t *testing.T) {
	for _, field := range []string{"request", "nativeSession", "plugin", "manifest", "sdkSession", "tool", "hash", "effect", "status"} {
		t.Run(field, func(t *testing.T) {
			a, _, h := setup(t)
			input, _, e := a.SDKCall(context.Background(), "w", h.HoldID, "", "forged", "dev.vilox.fixture", sdkPayload(), func(_ context.Context, c SDKCommand) (SDKReply, error) {
				r := sdkReply(c)
				switch field {
				case "request":
					r.Proof.RequestID = "other"
				case "nativeSession":
					r.Proof.NativeSessionID = "other"
				case "plugin":
					r.Proof.PluginID = "other"
				case "manifest":
					r.Proof.ManifestHash = "other"
				case "sdkSession":
					r.Proof.SDKSessionID = "other"
				case "tool":
					r.Proof.Tool = "other"
				case "hash":
					r.Proof.PayloadHash = "other"
				case "effect":
					r.Proof.Effect = "unknown"
				case "status":
					r.Proof.Status = "running"
				}
				return r, nil
			})
			if e == nil || input.Settlement != "interrupted" {
				t.Fatal(input, e)
			}
		})
	}
	for _, status := range []string{"failed", "rejected", "not-dispatched"} {
		t.Run(status, func(t *testing.T) {
			a, _, h := setup(t)
			input, _, e := a.SDKCall(context.Background(), "w", h.HoldID, "", "terminal", "dev.vilox.fixture", sdkPayload(), func(_ context.Context, c SDKCommand) (SDKReply, error) {
				r := sdkReply(c)
				r.Proof.Status = status
				r.Proof.Failure = "APP_FAILURE"
				if status == "rejected" {
					r.Proof.Effect = "not_applied"
				}
				if status == "not-dispatched" {
					r = SDKReply{Written: false}
					return r, context.Canceled
				}
				return r, nil
			})
			d := capturedDevice(t, a, context.Background(), h.DeviceID)
			if d.Fenced || d.ActiveInputID != "" {
				t.Fatal(input, e, d)
			}
			switch status {
			case "failed":
				if e != nil || input.Settlement != "settled_error" || !input.Partial {
					t.Fatal(input, e)
				}
			case "rejected":
				if e != nil || input.Settlement != "rejected_before_effect" || input.Partial {
					t.Fatal(input, e)
				}
			case "not-dispatched":
				if e == nil || input.Settlement != "not_sent" {
					t.Fatal(input, e)
				}
			}
		})
	}
}
func TestSDKCallStopCancelsAndJoinsProducerButKeepsUnknownFence(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	done := make(chan error, 1)
	var calls atomic.Int32
	go func() {
		_, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "stop-sdk", "dev.vilox.fixture", sdkPayload(), func(ctx context.Context, _ SDKCommand) (SDKReply, error) {
			calls.Add(1)
			close(entered)
			<-ctx.Done()
			close(cancelled)
			return SDKReply{Written: true}, ctx.Err()
		})
		done <- e
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("SDK did not dispatch")
	}
	d := capturedDevice(t, a, ctx, h.DeviceID)
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, e := a.Stop(stopCtx, "w", d)
	if e == nil {
		t.Fatal("stop borrowed native closure for SDK")
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("stop did not cancel SDK producer")
	}
	if e = <-done; e == nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
	d = capturedDevice(t, a, ctx, h.DeviceID)
	if !d.Fenced || d.ActiveInputID != "stop-sdk" {
		t.Fatal(d)
	}
}
func TestSDKCallOwnerChangeOrTerminalCommitFailureCannotPublishResult(t *testing.T) {
	for _, change := range []string{"owner", "session", "platform-identity", "preparation", "hold-owner", "hold-principal", "hold-kind", "commit"} {
		t.Run(change, func(t *testing.T) {
			a, _, h := setup(t)
			ctx := context.Background()
			if change == "commit" {
				admissionWriteHook(t, a, "input.settled", true, true, nil)
			}
			input, _, e := a.SDKCall(ctx, "w", h.HoldID, "", "changed-sdk", "dev.vilox.fixture", sdkPayload(), func(_ context.Context, c SDKCommand) (SDKReply, error) {
				if change != "commit" {
					d := capturedDevice(t, a, ctx, h.DeviceID)
					switch change {
					case "owner":
						d.HoldID = "new-owner"
					case "session":
						d.SessionID = "new-native"
					case "platform-identity":
						d.PlatformIdentityRef = "another-platform-identity"
					case "preparation":
						d.PreparationID = "new-preparation"
					default:
						holder := h
						switch change {
						case "hold-owner":
							holder.OwnerID = "new-owner"
						case "hold-principal":
							holder.PrincipalID = "another-principal"
						case "hold-kind":
							holder.OwnerKind = "run"
						}
						if e := a.Store.Put(ctx, "hold", h.HoldID, "w", holder); e != nil {
							t.Fatal(e)
						}
					}
					if e := a.Store.Put(ctx, "device", d.DeviceID, "", d); e != nil {
						t.Fatal(e)
					}
				}
				return sdkReply(c), nil
			})
			if e == nil || input.Settlement != "interrupted" {
				t.Fatal(input, e)
			}
			var result sdkResult
			if _, e = a.Store.Get(ctx, "app_sdk_result", input.InputID, &result); !errors.Is(e, store.ErrNotFound) {
				t.Fatal("unconfirmed result published", result, e)
			}
			if d := capturedDevice(t, a, ctx, h.DeviceID); !d.Fenced {
				t.Fatal(d)
			}
		})
	}
}

func TestSDKCallCarrierReconnectWithinOriginalNativeSessionKeepsKnownResult(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	input, _, err := a.SDKCall(ctx, "w", h.HoldID, "", "sdk-reconnect", "dev.vilox.fixture", sdkPayload(), func(_ context.Context, command SDKCommand) (SDKReply, error) {
		d := capturedDevice(t, a, ctx, h.DeviceID)
		d.ConnectionGeneration = "carrier-reconnect"
		if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
			t.Fatal(err)
		}
		return sdkReply(command), nil
	})
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal(input, err)
	}
}

func TestSDKCallSQLiteReopenKeepsUnknownOutsideNativeStoppedProof(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	input, _, err := a.SDKCall(ctx, "w", h.HoldID, "", "sdk-reopen", "dev.vilox.fixture", sdkPayload(), func(context.Context, SDKCommand) (SDKReply, error) {
		return SDKReply{Written: true}, errors.New("lost original reply")
	})
	if err == nil || input.Settlement != "interrupted" {
		t.Fatal(input, err)
	}
	root := a.Store.Root
	if err = a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	restarted := New(db, nil, []providers.Provider{p})
	if err = restarted.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	again, _, err := restarted.SDKCall(ctx, "w", h.HoldID, "", input.InputID, "dev.vilox.fixture", sdkPayload(), nil)
	if err == nil || again.InputID != input.InputID || again.Settlement != "interrupted" || restarted.releaseResolved(ctx, again) {
		t.Fatal(again, err)
	}
	d := capturedDevice(t, restarted, ctx, h.DeviceID)
	if _, err = restarted.Stop(ctx, "w", d); err == nil {
		t.Fatal("native stopped proof released recovered SDK effect")
	}
	d = capturedDevice(t, restarted, ctx, h.DeviceID)
	if !d.Fenced || d.ActiveInputID != input.InputID || restarted.releaseResolved(ctx, again) {
		t.Fatal(d, again)
	}
}

func TestSDKScopeSharesCurrentAndFrozenAppPolicyWithoutCreatingInput(t *testing.T) {
	a, _, manual := setup(t)
	ctx := context.Background()
	if _, _, e := a.SDKScope(ctx, "w", manual.HoldID, "", "foreign.app"); e == nil {
		t.Fatal("foreign scope")
	}
	if e := a.Release(ctx, "w", manual.HoldID); e != nil {
		t.Fatal(e)
	}
	var w contracts.Workspace
	if _, e := a.Store.Get(ctx, "workspace", "w", &w); e != nil {
		t.Fatal(e)
	}
	w.AllowedApps = map[string][]string{"android": {"second.app", "new.app"}}
	if e := a.Store.Put(ctx, "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	h, e := a.Acquire(ctx, "w", manual.DeviceID, "sdk-run", "run")
	if e != nil {
		t.Fatal(e)
	}
	run := contracts.Run{RunID: "sdk-run", WorkspaceID: "w", DefinitionHash: "sdk-definition", DeviceIDs: []string{h.DeviceID}, Kind: "regression"}
	attempt := contracts.Attempt{AttemptID: "sdk-attempt", RunID: run.RunID, DeviceID: h.DeviceID, HoldID: h.HoldID, DefinitionHash: run.DefinitionHash}
	definition := map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]string{"android": "dev.vilox.fixture"}, "allowedApps": map[string][]string{"android": {"second.app"}}}}}
	if e = a.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: "w", Value: run}, {Kind: "attempt", ID: attempt.AttemptID, Workspace: "w", Value: attempt}, {Kind: "definition", ID: run.DefinitionHash, Workspace: "w", Value: definition}}, "fixture", "sdk-scope", nil); e != nil {
		t.Fatal(e)
	}
	if _, _, e = a.SDKScope(ctx, "w", h.HoldID, attempt.AttemptID, "second.app"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = a.SDKScope(ctx, "w", h.HoldID, attempt.AttemptID, "new.app"); e == nil {
		t.Fatal("new live app widened frozen SDK scope")
	}
	w.AllowedApps = nil
	if e = a.Store.Put(ctx, "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	if _, _, e = a.SDKScope(ctx, "w", h.HoldID, attempt.AttemptID, "second.app"); e == nil {
		t.Fatal("revoked live app survived frozen grant")
	}
	run.CancelRequested = true
	if e = a.Store.Put(ctx, "run", run.RunID, "w", run); e != nil {
		t.Fatal(e)
	}
	if _, _, e = a.SDKScope(ctx, "w", h.HoldID, attempt.AttemptID, "dev.vilox.fixture"); e == nil {
		t.Fatal("cancelled attempt scope accepted")
	}
	inputs, e := a.Store.List(ctx, "input", "w")
	if e != nil || len(inputs) != 0 {
		t.Fatal("scope created fake input", len(inputs), e)
	}
}
