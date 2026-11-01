package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
	"dev.vilox/engine/internal/workersup"
)

// Protocol doubles exercise real Manager/Authority read admission. They do not
// establish any native device or renderer capability.
type captureReadBrowser struct {
	hook       func(context.Context) error
	mutations  int
	allowInput bool
}

func (b *captureReadBrowser) Verify(ctx context.Context) (webview.Owner, error) {
	if b.hook != nil {
		if err := b.hook(ctx); err != nil {
			return webview.Owner{}, err
		}
	}
	return webview.Owner{App: "dev.vilox.fixture", ProcessID: "10", ProcessStart: "birth", Proof: "fixture-owner"}, nil
}
func (b *captureReadBrowser) Targets(ctx context.Context) (webview.Inventory, error) {
	owner, err := b.Verify(ctx)
	if err != nil {
		return webview.Inventory{}, err
	}
	return webview.Inventory{Owner: owner, Targets: []webview.Target{{TargetID: "page", App: "dev.vilox.fixture", URL: "https://fixture.invalid/", Title: "fixture"}}}, nil
}
func (b *captureReadBrowser) Attach(context.Context, string) (webview.Page, error) { return b, nil }
func (b *captureReadBrowser) Close() error                                         { return nil }
func (b *captureReadBrowser) FrameDocument(context.Context, string) (webview.FrameDocument, error) {
	return webview.FrameDocument{}, errors.New("frame unsupported by this read-only protocol fixture")
}
func (b *captureReadBrowser) ValidateFrame(context.Context, string, webview.FrameDocument) error {
	return errors.New("frame unsupported by this read-only protocol fixture")
}
func (b *captureReadBrowser) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if mutation {
		b.mutations++
		if b.allowInput {
			return json.RawMessage(`{"result":{"value":{"phase":"completed"}}}`), nil
		}
		return nil, errors.New("unexpected mutation in read-only test")
	}
	if method == "Runtime.releaseObject" {
		return json.RawMessage(`{}`), nil
	}
	if method == "Runtime.evaluate" {
		return json.RawMessage(`{"result":{"objectId":"document"}}`), nil
	}
	if params["returnByValue"] == true {
		return json.RawMessage(`{"result":{"value":{"complete":true,"total":1,"elements":[{"nodeId":"","tag":"BUTTON","id":"subject","text":"read result","textComplete":true,"valueAvailable":false,"enabled":true,"visible":true,"editable":false,"focused":false,"bounds":{"x":2,"y":3,"width":100,"height":40}}]}}}`), nil
	}
	return json.RawMessage(`{"result":{"objectId":"captured-object"}}`), nil
}

type captureReadAdapter struct{ browser *captureReadBrowser }

func (a captureReadAdapter) Open(context.Context, contracts.Device, string, webview.Options, webview.Resources) (webview.Browser, error) {
	return a.browser, nil
}

func webCaptureReadFixture(t *testing.T) (*Orchestrator, contracts.Workspace, contracts.Attempt, *captureReadBrowser) {
	t.Helper()
	o, workspace, attempt := liveAgentAttempt(t)
	if err := o.Store.Put(context.Background(), "definition", attempt.DefinitionHash, workspace.WorkspaceID, workersup.Definition{Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	browser := &captureReadBrowser{}
	manager := webview.New(o.Store, o.Evidence, map[string]webview.Adapter{"android": captureReadAdapter{browser}})
	o.Authority.SetWebViews(manager)
	t.Cleanup(func() { _, _ = manager.CloseOwner(context.Background(), workspace.WorkspaceID, attempt.RunID) })
	return o, workspace, attempt, browser
}

func webReadParams(operation string, binding contracts.WebBinding) map[string]any {
	if operation == "web.bind" {
		return map[string]any{"url": "https://fixture.invalid/", "targetId": "page"}
	}
	if operation == "web.inspect" {
		return map[string]any{"contextId": binding.ContextID, "selector": map[string]any{"steps": []any{map[string]any{"kind": "testId", "value": "subject"}}}}
	}
	return map[string]any{}
}

func TestWebReadLatencyPreservesSourceAndAllowsStateValidatedDOMInput(t *testing.T) {
	for _, operation := range []string{"web.targets", "web.bind", "web.inspect"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			o, workspace, attempt, browser := webCaptureReadFixture(t)
			ctx := context.Background()
			var binding contracts.WebBinding
			if operation == "web.inspect" {
				value, err := o.webOperation(ctx, workspace, attempt, "web.bind", webReadParams("web.bind", binding))
				if err != nil {
					t.Fatal(err)
				}
				binding = value.(contracts.WebBinding)
			}
			var before []json.RawMessage
			var observation webview.NativeAnchor
			browser.hook = func(ctx context.Context) error {
				browser.hook = nil
				var err error
				before, err = o.Store.List(ctx, "web_native_anchor", workspace.WorkspaceID)
				if err != nil {
					return err
				}
				for _, raw := range before {
					var candidate webview.NativeAnchor
					if err := contracts.DecodeJSON(raw, &candidate); err != nil {
						return err
					}
					currentEnd := observation.StudioMonotonicEnd
					candidateEnd := candidate.StudioMonotonicEnd
					if candidateEnd > currentEnd {
						observation = candidate
					}
				}
				// Real elapsed read latency crosses the existing input boundary.
				// No production clock, timeout or observation is adjusted.
				select {
				case <-time.After(5100 * time.Millisecond):
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			value, err := o.webOperation(ctx, workspace, attempt, operation, webReadParams(operation, binding))
			if err != nil {
				t.Fatal("slow read inherited native input freshness", operation, err)
			}
			switch operation {
			case "web.targets":
				if targets := value.([]webview.Target); len(targets) != 1 {
					t.Fatal("read lost verified targets", targets)
				}
			case "web.bind":
				binding = value.(contracts.WebBinding)
				if binding.NativeAnchorID != observation.AnchorID {
					t.Fatal("binding silently refreshed its native basis", binding, observation.AnchorID)
				}
			case "web.inspect":
				inspection := value.(contracts.WebInspection)
				if inspection.Binding.NativeAnchorID != observation.AnchorID || !inspection.Complete || inspection.Total != 1 || inspection.EvidenceRef == "" {
					t.Fatal("inspection lost original native basis or evidence", inspection)
				}
			}
			if observation.AnchorID == "" {
				t.Fatal("read did not exercise a stored native observation")
			}
			if err := o.Authority.ValidateWebAnchorRead(ctx, workspace.WorkspaceID, attempt.HoldID, observation); err != nil {
				t.Fatal("read context invalidated without a state change", err)
			}
			after, err := o.Store.List(ctx, "web_native_anchor", workspace.WorkspaceID)
			if err != nil || len(before) != len(after) {
				t.Fatal("read created an extra native observation", len(before), len(after), err)
			}
			for index := range before {
				if !bytes.Equal(before[index], after[index]) {
					t.Fatal("read changed immutable native capture fields")
				}
			}
			inputs, err := o.Authority.Inputs(ctx, attempt.RunID)
			if err != nil || len(inputs) != 0 || browser.mutations != 0 {
				t.Fatal("debugger read sent input", inputs, browser.mutations, err)
			}
			if operation == "web.inspect" {
				inspection := value.(contracts.WebInspection)
				browser.allowInput = true
				params := map[string]any{"app": workspace.Apps["android"], "contextId": inspection.Binding.ContextID, "captureId": inspection.CaptureID, "selector": webReadParams(operation, binding)["selector"]}
				input, err := o.Authority.Input(ctx, workspace.WorkspaceID, attempt.HoldID, attempt.AttemptID, "slow-read-input", "web.click", params, observation.AnchorID)
				if err != nil || input.Settlement != "settled_ok" || browser.mutations != 1 {
					t.Fatal("unchanged context was rejected because its read took time", input, browser.mutations, err)
				}
				queried, err := o.Authority.Input(ctx, workspace.WorkspaceID, attempt.HoldID, attempt.AttemptID, "slow-read-input", "web.click", params, observation.AnchorID)
				if err != nil || queried.InputID != input.InputID || browser.mutations != 1 {
					t.Fatal("input query repeated the DOM mutation", queried, browser.mutations, err)
				}
				if _, err := o.Authority.Input(ctx, workspace.WorkspaceID, attempt.HoldID, attempt.AttemptID, "changed-generation-input", "web.click", params, observation.AnchorID); err == nil || browser.mutations != 1 {
					t.Fatal("prior input generation authorized a new mutation", browser.mutations, err)
				}
			}
		})
	}
}

func TestWebReadRejectsAuthorityChangesAcrossDebuggerWork(t *testing.T) {
	for _, condition := range []string{"epoch", "input-state", "hold", "cancelled"} {
		t.Run(condition, func(t *testing.T) {
			o, workspace, attempt, browser := webCaptureReadFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			browser.hook = func(context.Context) error {
				browser.hook = nil
				switch condition {
				case "epoch":
					device, err := o.Authority.Device(ctx, attempt.DeviceID)
					if err != nil {
						return err
					}
					device.Epoch = "2"
					return o.Store.Put(ctx, "device", device.DeviceID, "", device)
				case "input-state":
					_, err := o.Authority.Input(ctx, workspace.WorkspaceID, attempt.HoldID, attempt.AttemptID, "state-change", "launch", map[string]any{"app": workspace.Apps["android"]}, "")
					return err
				case "hold":
					hold, err := o.Authority.Hold(ctx, attempt.HoldID, workspace.WorkspaceID)
					if err != nil {
						return err
					}
					hold.State = "released"
					return o.Store.Put(ctx, "hold", hold.HoldID, workspace.WorkspaceID, hold)
				case "cancelled":
					cancel()
					return ctx.Err()
				}
				return nil
			}
			if _, err := o.webOperation(ctx, workspace, attempt, "web.targets", map[string]any{}); err == nil {
				t.Fatal("changed authority survived a debugger read", condition)
			}
			if browser.mutations != 0 {
				t.Fatal("failed read sent DOM input")
			}
		})
	}
}

func TestWebReadRequiresDeclaredWorkspaceAppBeforeDebuggerAccess(t *testing.T) {
	for _, sample := range []struct {
		name, app, code string
	}{
		{"missing", "", "WORKSPACE_APP_NOT_DECLARED"},
		{"different-app", "dev.vilox.other", "WEBVIEW_NATIVE_ANCHOR_REQUIRED"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			o, workspace, attempt, browser := webCaptureReadFixture(t)
			workspace.Apps = map[string]string{"android": sample.app}
			verified := false
			browser.hook = func(context.Context) error {
				verified = true
				return nil
			}
			if _, err := o.webOperation(context.Background(), workspace, attempt, "web.targets", map[string]any{}); err == nil || err.Error() != sample.code {
				t.Fatal("undeclared or cross-App read was not rejected at its scope boundary", err)
			}
			if verified || browser.mutations != 0 {
				t.Fatal("invalid App scope reached the debugger", verified, browser.mutations)
			}
		})
	}
}
