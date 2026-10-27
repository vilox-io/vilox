package orchestrator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Controlled canvas observations exercise projection/inference/dispatch, not
// platform rendering or device acceptance.
type goalCanvasProvider struct{ providers.Provider }

func (p goalCanvasProvider) Observe(ctx context.Context, device contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	raw, err := p.Provider.Observe(ctx, device, projection, options)
	if err != nil {
		return raw, err
	}
	if contracts.ObservationHasTree(projection) {
		raw.Tree = []contracts.UINode{}
		if projection == contracts.ObserveCombined {
			var capture contracts.NativeCaptureEvidence
			if err := contracts.DecodeJSON(raw.Capture, &capture); err != nil {
				return raw, err
			}
			capture.PeerTree = []contracts.UINode{}
			raw.Capture, err = json.Marshal(capture)
		}
	}
	return raw, err
}

func TestGoalCanvasDecisionsSeeActualPixelsAndDoNotRecaptureUnusedTrees(t *testing.T) {
	o, provider, attempt, groundingCalls := visualFixture(t, func(_ int, system string) map[string]any {
		if strings.Contains(system, "ModelVisualSearch") {
			return map[string]any{"status": "search_area", "bounds": []float64{0.1, 0.1, 0.9, 0.9}, "publicExplanation": "canvas area"}
		}
		return visualAnswer([]float64{0.25, 0.25, 0.75, 0.75})
	})
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{goalCanvasProvider{provider}})
	var decisions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readGoalDecision(t, r)
		var input []struct {
			Content []struct {
				Type     string `json:"type"`
				ImageURL string `json:"image_url"`
			} `json:"content"`
		}
		if json.Unmarshal(body.Input, &input) != nil || len(input) != 1 {
			t.Error("missing decision input")
		}
		images := 0
		for _, message := range input {
			for _, part := range message.Content {
				if part.Type == "input_image" && strings.HasPrefix(part.ImageURL, "data:image/png;base64,") {
					images++
				}
			}
		}
		if images != 1 {
			t.Errorf("canvas decision has %d actual images", images)
		}
		prefix := "Locate the goal"
		if decisions.Add(1) > 1 {
			prefix = "Finish goal"
		}
		writeGoalDecision(t, w, body, prefix)
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	result, err := o.runGoal(context.Background(), "w", attempt, contracts.GoalRequest{OperationID: "canvas", Goal: "Open the illustrated card", AllowVision: true})
	if err != nil || result.Status != "explored" || len(result.Inputs) != 1 || len(result.Steps) != 1 || !result.Steps[0].ModelRequired || decisions.Load() != 2 || groundingCalls.Load() != 2 {
		t.Fatal(result, err, decisions.Load(), groundingCalls.Load())
	}
	provider.mu.Lock()
	projections := append([]contracts.ObservationProjection(nil), provider.projections...)
	provider.mu.Unlock()
	if len(projections) != 4 || projections[0] != contracts.ObserveTree {
		t.Fatal("unexpected capture count", projections)
	}
	for _, projection := range projections[1:] {
		if projection != contracts.ObservePixels {
			t.Fatal("canvas path captured unused hierarchy", projections)
		}
	}
}
