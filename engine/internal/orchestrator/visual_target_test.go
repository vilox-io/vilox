package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// This fixture exercises real capture/evidence/model/Authority admission. Its
// native receipt is an isolated test injection, never platform acceptance.
type visualProvider struct {
	*testdevice.Provider
	reads       atomic.Int32
	inputs      atomic.Int32
	changed     atomic.Bool
	app         atomic.Bool
	mu          sync.Mutex
	commands    []contracts.NativeCommand
	projections []contracts.ObservationProjection
}

func (p *visualProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	raw, err := p.Provider.Observe(ctx, d, projection, options)
	if err != nil {
		return raw, err
	}
	p.reads.Add(1)
	p.mu.Lock()
	p.projections = append(p.projections, projection)
	p.mu.Unlock()
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(raw.Capture, &capture); err != nil {
		return raw, err
	}
	raw.Tree = visualEditableTree(raw.Tree)
	// Both samples come from separate fixture reads; annotate each sample's
	// own nodes so a disagreement cannot be concealed by copying the main tree.
	capture.PeerTree = visualEditableTree(capture.PeerTree)
	raw.Capture, err = json.Marshal(capture)
	if err != nil {
		return raw, err
	}
	if p.changed.Load() {
		img, err := png.Decode(bytes.NewReader(raw.Screenshot))
		if err != nil {
			return raw, err
		}
		canvas := image.NewNRGBA(img.Bounds())
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				canvas.Set(x, y, img.At(x, y))
			}
		}
		canvas.Set(180, 320, color.Black)
		var data bytes.Buffer
		if err := png.Encode(&data, canvas); err != nil {
			return raw, err
		}
		raw.Screenshot = data.Bytes()
	}
	if p.app.Load() {
		raw.AppContext = "another.app"
	}
	return raw, nil
}

func visualEditableTree(sample []contracts.UINode) []contracts.UINode {
	projected := append([]contracts.UINode(nil), sample...)
	for i := range projected {
		v := projected[i].ID == "username" || projected[i].ID == "password"
		projected[i].Editable = &v
	}
	return projected
}

func (p *visualProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.inputs.Add(1)
	p.mu.Lock()
	p.commands = append(p.commands, command)
	p.mu.Unlock()
	return p.Provider.Execute(ctx, d, command)
}

func visualFixture(t *testing.T, answer func(int, string) map[string]any) (*Orchestrator, *visualProvider, contracts.Attempt, *atomic.Int32) {
	t.Helper()
	o, base, a := scopedAttempt(t, "hierarchical")
	p := &visualProvider{Provider: base.Provider}
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
	o.Model = model.New(o.Store, o.Evidence)
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var system string
		_ = json.Unmarshal(request.Messages[0].Content, &system)
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(request.Messages[1].Content, &parts)
		var content []struct {
			Ref string `json:"evidenceRef"`
		}
		_ = json.Unmarshal([]byte(parts[0].Text), &content)
		var refs []string
		for _, item := range content {
			if item.Ref != "" {
				refs = append(refs, item.Ref)
			}
		}
		expected := 1
		if strings.Contains(parts[0].Text, "REFERENCE imageIndex=0") {
			expected = 2
			if !strings.Contains(parts[0].Text, "CURRENT imageIndex=1") || !strings.Contains(parts[0].Text, "relative ONLY to CURRENT") {
				t.Error("historical reference was not distinguished from current coordinates")
			}
		}
		if len(refs) != expected || len(parts) != expected+1 || parts[1].Type != "image_url" {
			t.Error("stage image/citation identity mismatch", len(refs), len(parts), expected)
		}
		decision := answer(int(calls.Add(1)), system)
		decision["evidenceRefs"] = refs
		raw, _ := json.Marshal(decision)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, raw)
	}))
	t.Cleanup(server.Close)
	configureAgentModel(t, o, "vision", server.URL)
	return o, p, a, calls
}

func visualAnswer(bounds []float64) map[string]any {
	return map[string]any{"status": "found", "bounds": bounds, "publicExplanation": "visible target"}
}

func visualPrincipal(a contracts.Attempt) authz.Principal {
	return authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
}

func locateFixtureTarget(t *testing.T, o *Orchestrator, a contracts.Attempt, precision string) contracts.VisualTargetResult {
	t.Helper()
	value, err := o.Op(context.Background(), visualPrincipal(a), "w", a.AttemptID, "agent.locate", map[string]any{"description": "the visible target", "precision": precision})
	if err != nil {
		t.Fatal(err)
	}
	return value.(contracts.VisualTargetResult)
}

func TestVisualRefineMapsBothStagesToOnePhysicalSourceAndPinsArtifacts(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(_ int, system string) map[string]any {
		if strings.Contains(system, "ModelVisualSearch") {
			return map[string]any{"status": "search_area", "bounds": []float64{0.1, 0.1, 0.9, 0.9}, "publicExplanation": "area"}
		}
		return visualAnswer([]float64{0.25, 0.25, 0.75, 0.75})
	})
	result := locateFixtureTarget(t, o, a, "refine")
	if calls.Load() != 2 || p.inputs.Load() != 0 || !reflect.DeepEqual(result.Bounds, []int64{108, 192, 252, 448}) || len(result.Frames) != 2 ||
		!reflect.DeepEqual(result.Frames[1].SourceBounds, []int64{36, 64, 324, 576}) || result.Frames[0].Role != "search" || result.Frames[1].Role != "precise" ||
		result.Frames[1].SourceScreenshotRef != result.ScreenshotRef {
		t.Fatal(result, calls.Load(), p.inputs.Load())
	}
	if err := contracts.Validate("VisualTargetResult", result); err != nil {
		t.Fatal(err)
	}
	var artifact visualTargetArtifact
	if _, err := o.Store.GetInWorkspace(context.Background(), "visual_target", result.TargetID, "w", &artifact); err != nil || artifact.Source.ObsID != result.ObservationID || artifact.Result.EvidenceID != result.EvidenceID {
		t.Fatal(artifact, err)
	}
	for _, ref := range append(result.EvidenceRefs, result.EvidenceID) {
		data, _, release, err := o.Evidence.ReadOwned(context.Background(), ref, "w")
		if err != nil || len(data) == 0 {
			t.Fatal("target source not readable", ref, err)
		}
		release()
	}
}

func TestVisualTargetInputRegroundsAndDuplicateReturnsBeforeCaptureOrModel(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(call int, _ string) map[string]any {
		if call == 1 {
			return visualAnswer([]float64{0.1, 0.1, 0.2, 0.2})
		}
		return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6})
	})
	result := locateFixtureTarget(t, o, a, "direct")
	params := map[string]any{"targetId": result.TargetID, "inputId": "visual-once", "operation": "tap"}
	value, err := o.Op(context.Background(), visualPrincipal(a), "w", a.AttemptID, "agent.targetInput", params)
	if err != nil || value.(contracts.NativeInput).Settlement != "settled_ok" {
		t.Fatal(value, err)
	}
	if calls.Load() != 2 || p.inputs.Load() != 1 {
		t.Fatal(calls.Load(), p.inputs.Load())
	}
	p.mu.Lock()
	command := p.commands[0]
	p.mu.Unlock()
	guardJSON, _ := json.Marshal(object(command.Params, "visualGuard")["bounds"])
	var guard []int64
	_ = json.Unmarshal(guardJSON, &guard)
	var initial contracts.Observation
	if _, err := o.Store.Get(context.Background(), "observation", result.ObservationID, &initial); err != nil {
		t.Fatal(err)
	}
	if x, _ := contracts.JSONInteger(command.Params["x"]); x != 180 || command.Observation.CaptureSeq == initial.CaptureSeq ||
		command.Observation.SessionID != command.SessionID ||
		!reflect.DeepEqual(guard, []int64{144, 256, 216, 384}) {
		t.Fatal("historical bounds reused or guard missing", command)
	}
	reads := p.reads.Load()
	again, err := o.Op(context.Background(), visualPrincipal(a), "w", a.AttemptID, "agent.targetInput", params)
	if err != nil || again.(contracts.NativeInput).InputID != "visual-once" || calls.Load() != 2 || p.reads.Load() != reads || p.inputs.Load() != 1 {
		t.Fatal("duplicate re-grounded/dispatched", again, err, calls.Load(), p.reads.Load(), reads)
	}
	params["targetId"] = "different-target"
	if _, err = o.Op(context.Background(), visualPrincipal(a), "w", a.AttemptID, "agent.targetInput", params); err == nil || err.Error() != "INPUT_ID_CONFLICT" || calls.Load() != 2 || p.reads.Load() != reads {
		t.Fatal("changed authored target reused input", err)
	}
	// A later distinct action may reuse the reference, but must ground again
	// after the first settled input changed InputStateHash.
	params["targetId"], params["inputId"] = result.TargetID, "visual-next"
	if _, err := o.Op(context.Background(), visualPrincipal(a), "w", a.AttemptID, "agent.targetInput", params); err != nil || calls.Load() != 3 || p.inputs.Load() != 2 {
		t.Fatal("settled input made a visual reference unusable or reused coordinates", err, calls.Load(), p.inputs.Load())
	}
}

func TestVisualUncertainInputReturnsOriginalUnknownWithoutAnotherModelCall(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(_ int, _ string) map[string]any { return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6}) })
	before, err := o.Authority.Device(context.Background(), a.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	result := locateFixtureTarget(t, o, a, "direct")
	if err := p.SetInputFault("visual-unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"targetId": result.TargetID, "inputId": "visual-unknown", "operation": "tap"}
	_, err = o.inputVisualTarget(context.Background(), visualPrincipal(a), "w", a, params)
	var uncertain *authority.Error
	if !errors.As(err, &uncertain) || uncertain.Code != "NATIVE_EXECUTION_INTERRUPTED" {
		t.Fatal(err)
	}
	after, err := o.Authority.Device(context.Background(), a.DeviceID)
	if err != nil || !after.Fenced || after.SessionID != before.SessionID {
		t.Fatal("uncertain visual input did not stop its original owner", after, err)
	}
	reads := p.reads.Load()
	again, err := o.inputVisualTarget(context.Background(), visualPrincipal(a), "w", a, params)
	if !errors.As(err, &uncertain) || uncertain.Code != "NATIVE_EXECUTION_INTERRUPTED" || again.InputID != "visual-unknown" || calls.Load() != 2 || p.reads.Load() != reads || p.inputs.Load() != 1 {
		t.Fatal("unknown repeated inference or input", again, err, calls.Load(), p.reads.Load(), reads)
	}
}

func TestVisualChangedCanvasStopsBeforeNativeInputEvenWithSameTree(t *testing.T) {
	var provider *visualProvider
	o, p, a, _ := visualFixture(t, func(call int, _ string) map[string]any {
		if call == 2 {
			provider.changed.Store(true)
		}
		return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6})
	})
	provider = p
	result := locateFixtureTarget(t, o, a, "direct")
	_, err := o.inputVisualTarget(context.Background(), visualPrincipal(a), "w", a, map[string]any{"targetId": result.TargetID, "inputId": "changed", "operation": "tap"})
	if err == nil || err.Error() != "VISUAL_TARGET_PIXELS_CHANGED" || p.inputs.Load() != 0 {
		t.Fatal(err, p.inputs.Load())
	}
}

func TestVisualTypeUsesOneRealEditableInputAndPreservesOriginalText(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(_ int, _ string) map[string]any { return visualAnswer([]float64{0.1, 0.16, 0.8, 0.23}) })
	result := locateFixtureTarget(t, o, a, "direct")
	value, err := o.inputVisualTarget(context.Background(), visualPrincipal(a), "w", a, map[string]any{"targetId": result.TargetID, "inputId": "visual-type", "operation": "type", "text": boundarySecret, "replace": true})
	if err != nil || value.Settlement != "settled_ok" || calls.Load() != 2 || p.inputs.Load() != 1 {
		t.Fatal(value, err, calls.Load(), p.inputs.Load())
	}
	p.mu.Lock()
	command := p.commands[0]
	p.mu.Unlock()
	if command.Operation != "type" || object(command.Params, "selector")["nodeId"] != "username" || command.Params["text"] != boundarySecret || command.Params["replace"] != true {
		t.Fatal("not one native editable field input", command.Operation, command.Params["selector"], command.Params["replace"])
	}
	encoded, _ := json.Marshal(value)
	if !bytes.Contains(encoded, []byte(boundarySecret)) {
		t.Fatal("author text lost in stored input")
	}
}

func TestVisualTargetRefusesCrossAttemptBeforeInference(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(_ int, _ string) map[string]any { return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6}) })
	result := locateFixtureTarget(t, o, a, "direct")
	other := a
	other.AttemptID = "another"
	reads := p.reads.Load()
	_, err := o.inputVisualTarget(context.Background(), visualPrincipal(other), "w", other, map[string]any{"targetId": result.TargetID, "inputId": "cross-attempt", "operation": "tap"})
	if err == nil || err.Error() != "VISUAL_TARGET_OUT_OF_SCOPE" || calls.Load() != 1 || p.reads.Load() != reads || p.inputs.Load() != 0 {
		t.Fatal(err, calls.Load(), p.reads.Load(), reads)
	}
}

func TestVisualTargetRejectsChangedAppBeforeAnotherModelCall(t *testing.T) {
	o, p, a, calls := visualFixture(t, func(_ int, _ string) map[string]any { return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6}) })
	ctx := context.Background()
	var definition ExplorationDefinition
	if _, err := o.Store.Get(ctx, "exploration_definition", "d", &definition); err != nil {
		t.Fatal(err)
	}
	definition.Workspace.AllowedApps = map[string][]string{"android": {"another.app"}}
	if err := o.Store.Put(ctx, "workspace", "w", "w", definition.Workspace); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "exploration_definition", "d", "w", definition); err != nil {
		t.Fatal(err)
	}
	result := locateFixtureTarget(t, o, a, "direct")
	p.app.Store(true)
	_, err := o.inputVisualTarget(ctx, visualPrincipal(a), "w", a, map[string]any{"targetId": result.TargetID, "inputId": "changed-app", "operation": "tap"})
	if err == nil || err.Error() != "VISUAL_TARGET_OWNER_CHANGED" || calls.Load() != 1 || p.inputs.Load() != 0 {
		t.Fatal(err, calls.Load(), p.inputs.Load())
	}
}

func TestVisualAbsenceAmbiguityAndCancellationPublishNoExecutableTarget(t *testing.T) {
	for _, status := range []string{"not_found", "ambiguous", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			o, p, a, _ := visualFixture(t, func(_ int, _ string) map[string]any {
				if status == "cancelled" {
					cancel()
					return visualAnswer([]float64{0.1, 0.1, 0.8, 0.8})
				}
				return map[string]any{"status": status, "publicExplanation": "no unique visible target"}
			})
			_, err := o.locateVisualTarget(ctx, "w", a, map[string]any{"description": "a target", "precision": "direct"})
			if err == nil || p.inputs.Load() != 0 {
				t.Fatal("unavailable target became executable", err, p.inputs.Load())
			}
			artifacts, err := o.Store.List(context.Background(), "visual_target", "w")
			if err != nil || len(artifacts) != 0 {
				t.Fatal("unavailable target published", len(artifacts), err)
			}
		})
	}
}

func TestVisualBoundsAndEditableFactsAreNeverGuessed(t *testing.T) {
	for _, bounds := range []any{[]float64{0.5, 0.5, 0.4, 0.6}, []float64{-0.1, 0, 1, 1}, []float64{0, 0, 1.1, 1}, []float64{0, 0, 0, 1}, []float64{0, 0}} {
		if _, err := visualDecisionRegion(bounds, image.Rect(10, 20, 110, 220)); err == nil {
			t.Fatal("invalid normalized bounds accepted", bounds)
		}
	}
	yes, no := true, false
	node := contracts.UINode{NodeID: "field", Enabled: true, Visible: &yes, Bounds: []int64{0, 0, 100, 100}, Editable: &yes}
	obs := contracts.Observation{TreeComplete: &yes, Tree: []contracts.UINode{node}, Projection: "combined"}
	if actual, err := visualEditable(obs, []int64{10, 10, 20, 20}); err != nil || actual.NodeID != "field" {
		t.Fatal(actual, err)
	}
	for _, condition := range []string{"incomplete", "unknown", "duplicate", "disabled"} {
		changed := obs
		changed.Tree = append([]contracts.UINode{}, obs.Tree...)
		switch condition {
		case "incomplete":
			changed.TreeComplete = &no
		case "unknown":
			changed.Tree[0].Editable = nil
		case "duplicate":
			changed.Tree = append(changed.Tree, node)
		case "disabled":
			changed.Tree[0].Enabled = false
		}
		if _, err := visualEditable(changed, []int64{10, 10, 20, 20}); err == nil {
			t.Fatal("guessed editable target", condition)
		}
	}
}
