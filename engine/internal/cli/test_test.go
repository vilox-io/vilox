package cli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type callFunc func(context.Context, string, string, map[string]any) (json.RawMessage, error)

func (f callFunc) Call(c context.Context, m, w string, p map[string]any) (json.RawMessage, error) {
	return f(c, m, w, p)
}
func TestTestWorkflowFreezesExactShardAndUsesProjectBinding(t *testing.T) {
	options, err := ParseTest([]string{"tests/a.vilox.ts", "--project", "ios", "--shard", "2/2"})
	if err != nil {
		t.Fatal(err)
	}
	calls := []string{}
	collections := 0
	c := callFunc(func(ctx context.Context, m, w string, p map[string]any) (json.RawMessage, error) {
		if _, ok := ctx.Deadline(); ok {
			t.Fatal("inserted a deadline")
		}
		calls = append(calls, m)
		switch m {
		case "workspace.list":
			if w != "" {
				t.Fatal(w)
			}
			return json.RawMessage(`[{"workspaceId":"ws","devices":{"ios":"ios-physical"}}]`), nil
		case "case.collect":
			collections++
			if w != "ws" || !reflect.DeepEqual(p["entryPoints"], []string{"tests/a.vilox.ts"}) {
				t.Fatal(w, p)
			}
			if collections == 1 {
				return json.RawMessage(`{"definitionHash":"full","manifest":[{"testId":"a"},{"testId":"b"},{"testId":"c"},{"testId":"d"}],"config":{"run":{"retry":{"max":2}}}}`), nil
			}
			run := p["config"].(map[string]any)["run"].(map[string]any)
			if !reflect.DeepEqual(run["testIds"], []string{"b", "d"}) || run["retry"] == nil {
				t.Fatal(run)
			}
			return json.RawMessage(`{"definitionHash":"shard"}`), nil
		case "case.freeze":
			if p["collectionId"] != "shard" {
				t.Fatal(p)
			}
			return json.RawMessage(`{"definitionHash":"shard"}`), nil
		case "run.start":
			if p["definitionHash"] != "shard" || !reflect.DeepEqual(p["deviceIds"], []string{"ios-physical"}) {
				t.Fatal(p)
			}
			return json.RawMessage(`{"runId":"run"}`), nil
		}
		t.Fatal(m)
		return nil, nil
	})
	raw, err := StartTest(context.Background(), c, "ws", options)
	if err != nil || !strings.Contains(string(raw), "run") || !reflect.DeepEqual(calls, []string{"workspace.list", "case.collect", "case.collect", "case.freeze", "run.start"}) {
		t.Fatal(string(raw), err, calls)
	}
}
func TestTestWorkflowNeverStartsAfterAuthorFailureOrEmptyShard(t *testing.T) {
	for _, empty := range []bool{false, true} {
		calls := 0
		authorErr := errors.New("fixture author error")
		c := callFunc(func(_ context.Context, m, w string, p map[string]any) (json.RawMessage, error) {
			calls++
			if m != "case.collect" {
				t.Fatalf("effect after collection failure: %s", m)
			}
			if !empty {
				return nil, authorErr
			}
			return json.RawMessage(`{"definitionHash":"full","manifest":[{"testId":"one"}]}`), nil
		})
		_, err := StartTest(context.Background(), c, "ws", TestOptions{Files: []string{"test.vilox.ts"}, Devices: []string{"device"}, ShardIndex: 2, ShardCount: 2})
		if err == nil || calls != 1 || !empty && !errors.Is(err, authorErr) {
			t.Fatal(err, calls)
		}
	}
}
func TestTestOptionsRejectUnsupportedOrAmbiguousRequests(t *testing.T) {
	for _, args := range [][]string{{"--watch"}, {"--debug"}, {"--shard", "0/2"}, {"--shard", "3/2"}, {"--project", "ios", "--device", "id"}, {"--definition", "hash", "test.ts"}, {"--device", "a", "--device", "a"}, {"--project", "ios", "--project", "android"}} {
		if _, err := ParseTest(args); err == nil {
			t.Fatal(args)
		}
	}
}
func TestDoctorReportsObservedStateAndPropagatesSetupErrors(t *testing.T) {
	calls := []string{}
	c := callFunc(func(_ context.Context, m, w string, p map[string]any) (json.RawMessage, error) {
		calls = append(calls, m)
		switch m {
		case "engine.status":
			return json.RawMessage(`{"state":"running"}`), nil
		case "device.list":
			if p["refresh"] != true {
				t.Fatal(p)
			}
			return json.RawMessage(`[{"deviceId":"ios","fenced":true,"readiness":{"native":{"status":"unavailable","checkedAt":"actual-time"}}}]`), nil
		case "device.preparations":
			return nil, errors.New("fixture setup unavailable")
		}
		t.Fatal(m)
		return nil, nil
	})
	d, err := Diagnose(context.Background(), c, "ws")
	if err == nil || err.Error() != "fixture setup unavailable" || len(d.Devices) != 1 || len(d.Suggestions) != 2 || len(calls) != 3 {
		t.Fatal(d, err, calls)
	}
}
