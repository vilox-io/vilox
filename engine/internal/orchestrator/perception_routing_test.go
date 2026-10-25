package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestQueryProjectionSelectsTheDeclaredPurposeAndOnlyRequestedEvidence(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var generated, visual atomic.Int32
	serve := func(counter *atomic.Int32, images int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			var request struct {
				Messages []struct {
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			var parts []struct{ Type, Text string }
			_ = json.Unmarshal(request.Messages[1].Content, &parts)
			count := 0
			for _, part := range parts {
				if part.Type == "image_url" {
					count++
				}
			}
			if count != images {
				t.Errorf("sent %d images, want %d", count, images)
			}
			var contents []struct {
				Kind        string `json:"kind"`
				EvidenceRef string `json:"evidenceRef"`
			}
			_ = json.Unmarshal([]byte(parts[0].Text), &contents)
			refs := []string{}
			for _, item := range contents {
				if item.EvidenceRef != "" {
					refs = append(refs, item.EvidenceRef)
				}
			}
			if len(refs) == 0 {
				t.Error("missing actual evidence citation", contents)
			}
			body, _ := json.Marshal(map[string]any{"value": "9007199254740993", "publicExplanation": "controlled protocol response", "evidenceRefs": refs})
			fmt.Fprintf(w, `{"model":"actual-response-model","choices":[{"message":{"content":%q}}]}`, body)
		}))
	}
	gen := serve(&generated, 0)
	defer gen.Close()
	vision := serve(&visual, 1)
	defer vision.Close()
	configureAgentModel(t, o, "generate", gen.URL)
	configureAgentModel(t, o, "vision", vision.URL)
	for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined} {
		value, err := o.agentQuery(context.Background(), "w", attempt, map[string]any{"projection": string(projection), "instruction": "Read the explicitly present account", "schema": map[string]any{"type": "string"}})
		if err != nil || value != "9007199254740993" {
			t.Fatal(value, err)
		}
	}
	if generated.Load() != 1 || visual.Load() != 2 {
		t.Fatal("query was routed by provider name instead of purpose", generated.Load(), visual.Load())
	}
	rows, err := o.Store.List(context.Background(), "observation", "w")
	if err != nil {
		t.Fatal(err)
	}
	projections := map[contracts.ObservationProjection]int{}
	for _, row := range rows {
		var capture contracts.Observation
		if err := contracts.DecodeJSON(row, &capture); err != nil {
			t.Fatal(err)
		}
		projections[capture.Projection]++
	}
	for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined} {
		if projections[projection] != 1 {
			t.Fatal(projections)
		}
	}
}
