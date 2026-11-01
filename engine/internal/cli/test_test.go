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
func TestTestWorkflowFreezesExactShardAndUsesDeclaredProject(t *testing.T) {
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
		case "case.collect":
			collections++
			if w != "ws" || p["project"] != "ios" || !reflect.DeepEqual(p["entryPoints"], []string{"tests/a.vilox.ts"}) {
				t.Fatal(w, p)
			}
			if collections == 1 {
				return json.RawMessage(`{"definitionHash":"full","manifest":[{"testId":"a"},{"testId":"b"},{"testId":"c"},{"testId":"d"}],"config":{"selectedProject":{"name":"ios","platform":"ios","deviceIds":["ios-physical"]},"run":{"retry":{"max":2}}}}`), nil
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
	if err != nil || !strings.Contains(string(raw), "run") || !reflect.DeepEqual(calls, []string{"case.collect", "case.collect", "case.freeze", "run.start"}) {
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
	for _, args := range [][]string{{"--reporter", "unknown"}, {"--reporter", "html,html"}, {"--watch=true"}, {"--debug=true"}, {"--shard", "0/2"}, {"--shard", "3/2"}, {"--definition", "hash", "--project", "ios"}, {"--definition", "hash", "test.ts"}, {"--device", "a", "--device", "a"}, {"--project", "ios", "--project", "android"}} {
		if _, err := ParseTest(args); err == nil {
			t.Fatal(args)
		}
	}
}
func TestExplicitDebugPassesRunOptionWithoutChangingDefinition(t *testing.T) {
	caller := callFunc(func(_ context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
		if method != "run.start" || workspace != "w" || params["definitionHash"] != "frozen" || params["debug"] != true {
			t.Fatal(method, workspace, params)
		}
		return json.RawMessage(`{"runId":"debug-run"}`), nil
	})
	if _, err := StartTest(context.Background(), caller, "w", TestOptions{Definition: "frozen", Devices: []string{"d"}, Debug: true}); err != nil {
		t.Fatal(err)
	}
}
