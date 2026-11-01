package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStartupMetricsPreservePhaseErrorAndNeverLogItsPayload(t *testing.T) {
	var output bytes.Buffer
	now := time.Unix(10, 0)
	metrics := newStartupMetrics(slog.New(slog.NewJSONHandler(&output, nil)), func() time.Time { return now })
	original := errors.New("secret-token-and-private-document")
	ctx := context.WithValue(context.Background(), struct{}{}, "original-context")
	calls := []string{}
	if err := metrics.run(ctx, "store.open", func(actual context.Context) error {
		if actual != ctx {
			t.Fatal("startup changed context")
		}
		calls = append(calls, "open")
		now = now.Add(25 * time.Millisecond)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := metrics.run(ctx, "workers.recover", func(context.Context) error {
		calls = append(calls, "recover")
		now = now.Add(8 * time.Millisecond)
		return original
	}); err != original {
		t.Fatal("startup replaced the original recovery error", err)
	}
	metrics.finish(original)
	if !reflect.DeepEqual(calls, []string{"open", "recover"}) || strings.Contains(output.String(), original.Error()) {
		t.Fatal("startup reordered/replayed recovery or leaked its body", output.String())
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 {
		t.Fatal(output.String())
	}
	for i, expected := range []struct {
		phase          string
		elapsed, total float64
		success        bool
	}{{"store.open", 25, 25, true}, {"workers.recover", 8, 33, false}, {"startup", 33, 33, false}} {
		var actual map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &actual); err != nil {
			t.Fatal(err)
		}
		if actual["phase"] != expected.phase || actual["elapsedMs"] != expected.elapsed || actual["totalMs"] != expected.total || actual["success"] != expected.success {
			t.Fatal(actual, expected)
		}
	}
}

func TestStartupMetricsReadyExcludesLaterServiceLifetime(t *testing.T) {
	var output bytes.Buffer
	now := time.Unix(10, 0)
	metrics := newStartupMetrics(slog.New(slog.NewJSONHandler(&output, nil)), func() time.Time { return now })
	now = now.Add(125 * time.Millisecond)
	metrics.becameReady()
	now = now.Add(time.Hour)
	metrics.finish(errors.New("later shutdown"))
	var actual map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &actual); err != nil {
		t.Fatal("shutdown produced a second startup metric", err, output.String())
	}
	if actual["phase"] != "ready" || actual["elapsedMs"] != float64(125) || actual["totalMs"] != float64(125) || actual["success"] != true {
		t.Fatal(actual)
	}
}
