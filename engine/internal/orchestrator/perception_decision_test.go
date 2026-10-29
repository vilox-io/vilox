package orchestrator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
)

// Image decisions use the configured finite-question protocol. A protocol
// fixture proves routing and actual image identity, not model accuracy.
func TestGoalDecisionProtocolsRemainIndependentOfPerceptionPurpose(t *testing.T) {
	for _, scenario := range []struct {
		protocol string
		images   bool
	}{{"openai-decisions", false}, {"typesafe-systemone", false}, {"typesafe-systemone", true}} {
		name := scenario.protocol
		if scenario.images {
			name += "-images"
		}
		t.Run(name, func(t *testing.T) {
			o, _, attempt := liveAgentAttempt(t)
			var calls atomic.Int32
			expectedImage := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["messages"] != nil {
					t.Error("decision silently became generation")
				}
				raw, _ := json.Marshal(body)
				if expectedImage != "" && !strings.Contains(string(raw), expectedImage) {
					t.Error("decision did not receive actual current pixels")
				}
				if expectedImage == "" && (body["assets"] != nil || strings.Contains(string(raw), "input_image")) {
					t.Error("tree decision acquired an image")
				}
				if scenario.protocol == "typesafe-systemone" {
					if scenario.images && r.Header.Get("TypeSafe-Danger-Zone-Images") != "true" {
						t.Error("Jev image opt-in missing")
					}
					w.Write([]byte(`{"model":"actual-jev","answers":{"next":{"type":"choice","choice":"finish","confidence":1,"probabilities":{"finish":1,"none":0}}}}`))
				} else {
					w.Write([]byte(`{"model":"actual-decision","answers":[{"name":"next","type":"choice","choice":"finish","confidence":1,"probabilities":[{"value":"finish","probability":1},{"value":"none","probability":0}]}]}`))
				}
			}))
			defer server.Close()
			_, err := configureModelConnection(context.Background(), o.Model, "w", model.Config{ConnectionID: "decision", Provider: "local", Protocol: scenario.protocol, Endpoint: server.URL, Model: "selected", ExperimentalImages: scenario.images}, model.DecideCapability)
			if err != nil {
				t.Fatal(err)
			}
			for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels} {
				observation, err := o.agentObservation(context.Background(), "w", attempt, projection)
				if err != nil {
					t.Fatal(err)
				}
				if observation.ScreenshotRef != "" {
					raw, _, release, err := o.Evidence.ReadOwned(context.Background(), observation.ScreenshotRef, "w")
					if err != nil {
						t.Fatal(err)
					}
					expectedImage = base64.StdEncoding.EncodeToString(raw)
					release()
				}
				state, err := goalDecisionState(observation, contracts.GoalRequest{Goal: "inspect"}, publicActionHistory{})
				if err != nil {
					t.Fatal(err)
				}
				answers, err := o.goalDecisions(context.Background(), "w", attempt, observation, contracts.GoalRequest{Goal: "inspect"}, state, []model.Question{{Name: "next", Type: "choice", Instructions: "Choose or decline", Choices: []model.Choice{{Value: "finish", Description: "Finish exploration"}, {Value: "none", Description: "No applicable action"}}}})
				if projection == contracts.ObservePixels && scenario.protocol == "typesafe-systemone" && !scenario.images {
					if err == nil || err.Error() != "MODEL_EXPERIMENTAL_IMAGES_DISABLED" || calls.Load() != 1 {
						t.Fatal("unsupported Jev image input was hidden", err, calls.Load())
					}
				} else if err != nil || len(answers) != 1 || answers[0].Choice != "finish" {
					t.Fatal(answers, err)
				}
			}
		})
	}
}
