package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func decisionFixture() DecisionRequest {
	return DecisionRequest{ObservationID: "obs-current", State: map[string]any{"goal": "choose current target", "exactId": json.Number("9007199254740993")}, Questions: []Question{
		{Name: "target", Type: "choice", Instructions: "Select the current button, or none.", Choices: []Choice{{"button", "the visible button"}, {"none", "target absent"}}},
		{Name: "visible", Type: "predicate", Instructions: "Is the button visible?"},
		{Name: "severity", Type: "score", Instructions: "Rate severity.", Levels: []Level{{"low", "cosmetic"}, {"high", "blocking"}}},
	}}
}

func TestNativeDecisionProtocolsSendOneBatchAndPreserveActualStatistics(t *testing.T) {
	for _, protocol := range []string{"openai-decisions", "typesafe-systemone"} {
		t.Run(protocol, func(t *testing.T) {
			gateway, workspace := setupModel(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["messages"] != nil || body["response_format"] != nil {
					t.Error("decision used generation protocol")
				}
				if protocol == "openai-decisions" {
					var questions []Question
					if json.Unmarshal(body["questions"], &questions) != nil || len(questions) != 3 || questions[0].Choices[1].Value != "none" {
						t.Error("choice domain changed")
					}
					if !strings.Contains(string(body["input"]), "9007199254740993") {
						t.Error("exact state value lost")
					}
					_, _ = w.Write([]byte(`{"model":"actual-openai-model","answers":[{"name":"target","type":"choice","choice":"button","confidence":0.8,"probabilities":[{"value":"button","probability":0.9},{"value":"none","probability":0.1}]},{"name":"visible","type":"predicate","probability":0.95},{"name":"severity","type":"score","score":0.25,"confidence":0.5,"probabilities":[{"value":0,"label":"low","probability":0.75},{"value":1,"label":"high","probability":0.25}]}]}`))
				} else {
					var questions map[string]struct {
						Type     string
						Criteria json.RawMessage
					}
					if json.Unmarshal(body["questions"], &questions) != nil || len(questions) != 3 || questions["visible"].Type != "noul" {
						t.Error("TypeSafe question encoding")
					}
					if !strings.Contains(string(body["state"]), "9007199254740993") {
						t.Error("exact state value lost")
					}
					_, _ = w.Write([]byte(`{"model":"actual-jev-model","answers":{"target":{"type":"choice","choice":"button","confidence":0.8,"probabilities":{"button":0.9,"none":0.1}},"visible":{"type":"noul","noul":0.95},"severity":{"type":"score","score":0.25,"confidence":0.5,"legend":{"0":"low","1":"high"},"probabilities":{"0":0.75,"1":0.25}}}}`))
				}
			}))
			defer server.Close()
			config := boundaryConfig(workspace, server.URL)
			config.Protocol = protocol
			session := &Session{Started: time.Now()}
			result, err := gateway.Decide(context.Background(), workspace, "attempt", config, session, decisionFixture())
			if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || len(result.Answers) != 3 || result.ObservationID != "obs-current" || session.Calls != 1 {
				t.Fatal(result, calls.Load(), session.Calls)
			}
			if result.Answers[0].Choice != "button" || *result.Answers[0].Confidence != 0.8 || result.Answers[1].Confidence != nil || *result.Answers[1].Probability != 0.95 || *result.Answers[2].Score != 0.25 {
				t.Fatal("provider statistics changed", result)
			}
		})
	}
}

func TestDecisionRefusalDoesNotInventAnAnswerOrDiscardOtherAnswers(t *testing.T) {
	request := decisionFixture()
	request.Questions = request.Questions[:2]
	result, err := decodeDecision(Config{Protocol: "openai-decisions"}, request, []byte(`{"model":"actual","answers":[{"name":"target","type":"refusal"},{"name":"visible","type":"predicate","probability":0}]}`))
	if err != nil || result.Answers[0].Type != "refusal" || result.Answers[0].Choice != "" || result.Answers[0].Confidence != nil || *result.Answers[1].Probability != 0 {
		t.Fatal(result, err)
	}
}

func TestTypeSafePreservesRoundedProbabilityDistribution(t *testing.T) {
	request := decisionFixture()
	request.Questions = request.Questions[:1]
	// A live Jev navigation response reproduced a 0.99 total. Its published
	// contract and SDK require approximate, not exact, normalization.
	result, err := decodeDecision(Config{Protocol: "typesafe-systemone"}, request, []byte(`{"model":"jev-1.14.0","answers":{"target":{"type":"choice","choice":"button","confidence":0.94,"probabilities":{"button":0.97,"none":0.02}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	answer := result.Answers[0]
	if answer.Choice != "button" || *answer.Confidence != 0.94 || len(answer.Probabilities) != 2 || answer.Probabilities[0].Probability != 0.97 || answer.Probabilities[1].Probability != 0.02 {
		t.Fatal("rounded provider statistics were changed", answer)
	}
	for _, raw := range []string{
		`{"type":"choice","choice":"foreign","confidence":0.94,"probabilities":{"button":0.97,"none":0.02}}`,
		`{"type":"choice","choice":"button","probabilities":{"button":0.97,"none":0.02}}`,
		`{"type":"choice","choice":"button","confidence":0.94,"probabilities":{"button":0.97}}`,
		`{"type":"choice","choice":"button","confidence":0.94,"probabilities":{"button":1.2,"none":0.02}}`,
	} {
		if _, err := decodeDecision(Config{Protocol: "typesafe-systemone"}, request, []byte(`{"model":"jev-1.14.0","answers":{"target":`+raw+`}}`)); err == nil {
			t.Fatal("invalid provider statistics accepted", raw)
		}
	}
}

func TestDecisionRejectsMalformedDomainsAndMissingStatisticsWithoutRetry(t *testing.T) {
	request := decisionFixture()
	request.Questions = request.Questions[:1]
	for _, answer := range []string{
		`{"name":"target","type":"choice","choice":"invented","confidence":1,"probabilities":[{"value":"button","probability":1},{"value":"none","probability":0}]}`,
		`{"name":"target","type":"choice","choice":"button","probabilities":[{"value":"button","probability":1},{"value":"none","probability":0}]}`,
		`{"name":"target","type":"choice","choice":"button","confidence":1}`,
		`{"name":"foreign","type":"choice","choice":"button","confidence":1,"probabilities":[{"value":"button","probability":1},{"value":"none","probability":0}]}`,
	} {
		gateway, workspace := setupModel(t)
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = w.Write([]byte(`{"model":"actual","answers":[` + answer + `]}`))
		}))
		config := boundaryConfig(workspace, server.URL)
		config.Protocol = "openai-decisions"
		_, err := gateway.Decide(context.Background(), workspace, "attempt", config, &Session{Started: time.Now()}, request)
		server.Close()
		if err == nil || calls.Load() != 1 {
			t.Fatal("invalid answer accepted or retried", err, calls.Load())
		}
	}
}

func TestDecisionCapabilitiesAndExperimentalImagesAreExplicit(t *testing.T) {
	request := decisionFixture()
	request.Images = []DecisionImage{{Reference: "image-current", PNGBase64: "controlled-image-bytes"}}
	config := Config{Protocol: "typesafe-systemone", Model: "chosen"}
	if _, err := decisionBody(config, request); err == nil || err.Error() != "MODEL_EXPERIMENTAL_IMAGES_DISABLED" {
		t.Fatal(err)
	}
	config.ExperimentalImages = true
	body, err := decisionBody(config, request)
	if err != nil || body["assets"] == nil {
		t.Fatal(body, err)
	}
	request.Questions[0].Choices = append(request.Questions[0].Choices, request.Questions[0].Choices[0])
	if _, err := decisionBody(config, request); err == nil {
		t.Fatal("duplicate candidates accepted")
	}
	gateway, workspace := setupModel(t)
	config = boundaryConfig(workspace, "http://127.0.0.1:1")
	config.Protocol = "chat-completions"
	if _, err := gateway.Decide(context.Background(), workspace, "attempt", config, &Session{Started: time.Now()}, decisionFixture()); err == nil || err.Error() != "MODEL_DECISION_PROTOCOL_REQUIRED" {
		t.Fatal("generation silently substituted for decision", err)
	}
}
