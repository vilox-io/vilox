package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestAuthorPlanLiteralSurvivesRealCollectionAndAttempt(t *testing.T) {
	payload := map[string]any{"__proto__": map[string]any{"preserved": "Ω🙂汉字"}, "constructor": "own constructor", "nested": []any{map[string]any{"__proto__": "literal data", "text": "\"\\\n</script>"}}}
	plan := authorPlan{Options: map[string]any{"requires": map[string]any{"data": "value"}}, Setup: []authorPlanStep{{Operation: "launch", Params: map[string]any{}}}, Cleanup: []authorPlanStep{{Operation: "terminate", Params: map[string]any{}}}, Steps: []authorPlanStep{{Operation: "check.value", Params: map[string]any{"obligationId": "data", "actual": payload, "expected": payload}}}}
	source, err := compileAuthorPlan("data fidelity", plan)
	if err != nil {
		t.Fatal(err)
	}
	calls := runCompiledAuthor(t, source, true)
	for _, call := range calls {
		if call.Params["operation"] == "check.value" {
			params := call.Params["params"].(map[string]any)
			if !reflect.DeepEqual(params["actual"], payload) || !reflect.DeepEqual(params["expected"], payload) {
				t.Fatalf("data changed at Worker operation boundary: %#v", params)
			}
			return
		}
	}
	t.Fatal("compiled check did not run")
}

func TestGoalCompilerPreservesOptionalInputPresenceInActualWorker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inputs map[string]contracts.GoalInput
	}{
		{name: "omitted"}, {name: "explicit empty", inputs: map[string]contracts.GoalInput{}}, {name: "supplied", inputs: map[string]contracts.GoalInput{"account": {Text: "9007199254740993 Ω🙂", Replace: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: "inspect supplied input", Inputs: tc.inputs}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{{Operation: "vision", ModelRequired: true}}}, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range runCompiledAuthor(t, source, false) {
				if call.Params["operation"] == "agent.act" {
					params := call.Params["params"].(map[string]any)
					value, present := params["inputs"]
					if present != (tc.inputs != nil) {
						t.Fatal("input presence changed", params)
					}
					if present {
						raw, _ := json.Marshal(tc.inputs)
						var expected any
						if err := json.Unmarshal(raw, &expected); err != nil {
							t.Fatal(err)
						}
						if !reflect.DeepEqual(value, expected) {
							t.Fatal("input value changed", value, expected)
						}
					}
					return
				}
			}
			t.Fatal("generated model call did not run")
		})
	}
}

func TestAuthorPlanRejectsCaptureHandlesWithoutRestrictingPayloadFields(t *testing.T) {
	for _, selector := range []any{map[string]any{"nodeId": "capture:1"}, map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "list"}, "locator": map[string]any{"nodeId": "capture:2"}}} {
		_, err := compileAuthorStep(authorPlanStep{Operation: "native.action", Params: map[string]any{"action": "tap", "selector": selector}})
		if err == nil || err.Error() != "AUTHOR_PLAN_CAPTURE_ANCHOR_FORBIDDEN" {
			t.Fatal("capture-local selector was frozen", err)
		}
	}
	if _, err := compileAuthorPlan("data", authorPlan{Options: map[string]any{"requires": map[string]any{"data": "value"}}, Setup: []authorPlanStep{}, Cleanup: []authorPlanStep{}, Steps: []authorPlanStep{{Operation: "check.value", Params: map[string]any{"obligationId": "data", "actual": map[string]any{"nodeId": "ordinary business data"}, "expected": map[string]any{"nodeId": "ordinary business data"}}}}}); err != nil {
		t.Fatal("payload field mistaken for capture handle", err)
	}
}

// Collect and execute the real immutable Worker artifact. The RPC transport
// double validates canonical operations; it does not claim mobile acceptance.
func runCompiledAuthor(t *testing.T, source string, qualify bool) []contracts.APIRequest {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("/tmp", "vilox-ts-data-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	socket := filepath.Join(socketDir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []contracts.APIRequest
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		if err := contracts.Validate("AttemptOperationRequest", request.Params); err != nil {
			t.Error(err)
			http.Error(w, "contract", 400)
			return
		}
		mu.Lock()
		calls = append(calls, request)
		mu.Unlock()
		var result any = map[string]any{"settlement": "settled_ok"}
		if request.Params["operation"] == "agent.act" {
			params := request.Params["params"].(map[string]any)
			result = map[string]any{"operationId": params["operationId"], "status": "explored", "stage": "finished", "code": "", "inputs": []any{}, "steps": []any{}, "evidenceRefs": []any{}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	go server.Serve(listener)
	defer server.Close()
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap, Socket: socket}
	defer func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	def, err := sup.CollectSource(ctx, "w", t.TempDir(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if qualify {
		if err = workersup.ValidateQualification(def); err != nil {
			t.Fatal("static SDK data became unproven", err)
		}
	}
	if err = db.Put(ctx, "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: "device"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", Platform: "android"}); err != nil {
		t.Fatal(err)
	}
	result, err := sup.ExecuteAttempt(ctx, def, def.Manifest[0].TestID, "attempt", "device", "token", 10*time.Second)
	if err != nil || result["status"] != "completed" {
		t.Fatal(result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]contracts.APIRequest{}, calls...)
}
