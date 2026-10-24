package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func readinessCandidate(d contracts.Device) contracts.NativeCandidate {
	return contracts.NativeCandidate{CaptureSeq: "1", Epoch: d.Epoch, ProviderInstance: d.ProviderInstance,
		AppContext: "dev.vilox.demo", TreeStructure: "hierarchical", TreeComplete: true, Tree: []contracts.UINode{},
		Viewport: map[string]any{"physicalSize": []int{360, 640}, "logicalSize": []int{360, 640}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}},
		Source:   contracts.NativeCaptureSource{JournalInstanceID: d.JournalInstanceID, ControllerBinding: d.ControllerBinding}}
}

func TestCandidateReadHasIndependentTypedBoundaryAndNoObservationFallback(t *testing.T) {
	d := contracts.Device{DeviceID: "device", Epoch: "epoch", ControllerBinding: "controller", ProviderInstance: "provider", JournalInstanceID: "journal"}
	for _, scenario := range []string{"ready", "changed", "wrong-error-method", "foreign-source", "pixels", "missing-completeness"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/v1/candidate" || r.Method != http.MethodPost || r.Header.Get("X-Vilox-Read-Lifetime") != "connection" {
					t.Error("candidate used another transport", r.URL.Path, r.Header)
				}
				var request map[string]string
				if json.NewDecoder(r.Body).Decode(&request) != nil || request["epoch"] != d.Epoch || request["controllerBinding"] != d.ControllerBinding {
					t.Error("candidate lost its connection binding", request)
				}
				w.Header().Set("Content-Type", "application/json")
				if scenario == "changed" || scenario == "wrong-error-method" {
					method := "candidate"
					if scenario == "wrong-error-method" {
						method = "observe"
					}
					w.WriteHeader(500)
					json.NewEncoder(w).Encode(contracts.NativeReadError{Method: method, Code: "NATIVE_OBSERVATION_CAPTURE_CHANGED"})
					return
				}
				candidate := readinessCandidate(d)
				if scenario == "foreign-source" {
					candidate.Source.JournalInstanceID = "other-journal"
				}
				encoded, _ := json.Marshal(candidate)
				var value map[string]any
				json.Unmarshal(encoded, &value)
				if scenario == "pixels" {
					value["screenshot"] = "not-a-readiness-fact"
				}
				if scenario == "missing-completeness" {
					delete(value, "treeComplete")
				}
				json.NewEncoder(w).Encode(value)
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			registry := NewRegistry()
			if err = registry.Bind(d, agent); err != nil {
				t.Fatal(err)
			}
			candidate, err := registry.ObserveCandidate(context.Background(), d)
			if calls != 1 {
				t.Fatal("read retried or fell back", calls)
			}
			if scenario == "ready" {
				if err != nil || candidate.CaptureSeq != "1" {
					t.Fatal(candidate, err)
				}
				return
			}
			want := "NATIVE_OBSERVATION_VALIDATION_FAILED"
			if scenario == "changed" {
				want = "NATIVE_OBSERVATION_CAPTURE_CHANGED"
			}
			if scenario == "wrong-error-method" {
				want = "NATIVE_OBSERVATION_RESPONSE_INVALID"
			}
			if NativeReadFailureCode(err) != want {
				t.Fatal(scenario, err, want)
			}
		})
	}
}

func TestCandidateGeometryAndTreeMustBeActualBoundedFacts(t *testing.T) {
	d := contracts.Device{Epoch: "epoch", ProviderInstance: "provider", JournalInstanceID: "journal", ControllerBinding: "controller"}
	for _, change := range []func(*contracts.NativeCandidate){
		func(c *contracts.NativeCandidate) { c.CaptureSeq = "0" },
		func(c *contracts.NativeCandidate) { c.Viewport["physicalSize"] = []float64{360.5, 640} },
		func(c *contracts.NativeCandidate) { c.Viewport["physicalSize"] = []int{10000, 10000} },
		func(c *contracts.NativeCandidate) { c.Viewport["transform"] = []int{0, 0, 0, 0, 0, 0} },
		func(c *contracts.NativeCandidate) {
			c.Tree = []contracts.UINode{{NodeID: "unknown-visibility", Bounds: []int64{0, 0, 10, 10}}}
		},
		func(c *contracts.NativeCandidate) { c.Source.ControllerBinding = "different" },
	} {
		candidate := readinessCandidate(d)
		change(&candidate)
		if err := ValidateCandidate(candidate, d); err == nil {
			t.Fatal("invalid readiness facts accepted", candidate)
		}
	}
}
