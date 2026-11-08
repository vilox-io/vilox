package model

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func visualModelCapture(t *testing.T, g *Gateway, workspace string) string {
	t.Helper()
	var w contracts.Workspace
	if _, err := g.Store.Get(context.Background(), "workspace", workspace, &w); err != nil {
		t.Fatal(err)
	}
	w.Apps = map[string]string{"android": "dev.vilox.fixture"}
	if err := g.Store.Put(context.Background(), "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	_, shot := modelCapture(t, g, workspace, "target")
	return shot
}

func TestVisualModelUsesCitedImagesAndRecordsAllStages(t *testing.T) {
	g, workspace := setupModel(t)
	shot := visualModelCapture(t, g, workspace)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		var system string
		_ = json.Unmarshal(request.Messages[0].Content, &system)
		var parts []struct{ Type, Text string }
		_ = json.Unmarshal(request.Messages[1].Content, &parts)
		if len(parts) != 2 || parts[1].Type != "image_url" || !strings.Contains(parts[0].Text, shot) || !strings.Contains(parts[0].Text, `"imageIndex":0`) {
			t.Error("image citation missing", parts)
		}
		status := "found"
		if strings.Contains(system, "ModelVisualSearch") {
			status = "search_area"
		}
		calls.Add(1)
		decision, _ := json.Marshal(map[string]any{"status": status, "bounds": []float64{0.1, 0.2, 0.8, 0.9}, "publicExplanation": "observed", "evidenceRefs": []string{shot}})
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, decision)
	}))
	defer server.Close()
	config := boundaryConfig(workspace, server.URL)
	session := &Session{Started: time.Now()}
	for _, definition := range []string{"ModelVisualSearch", "ModelVisualGround"} {
		value, err := g.Generate(context.Background(), workspace, "attempt", config, session, definition, []string{shot}, "visible target")
		if err != nil || contracts.Validate(definition, value) != nil {
			t.Fatal(value, err)
		}
	}
	if _, err := g.Generate(context.Background(), workspace, "attempt", config, session, "ModelVisualGround", []string{shot}, "visible target"); err != nil || calls.Load() != 3 || session.Calls != 3 {
		t.Fatal("visual stages were limited or not recorded", err, calls.Load(), session.Calls)
	}
}

func TestVisualModelOutputCannotCiteAnotherImageOrInventBoundsOnAbsence(t *testing.T) {
	for _, condition := range []string{"foreign-ref", "missing-bounds", "absence-bounds"} {
		t.Run(condition, func(t *testing.T) {
			g, workspace := setupModel(t)
			shot := visualModelCapture(t, g, workspace)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				decision := map[string]any{"status": "found", "bounds": []float64{0.1, 0.1, 0.8, 0.8}, "publicExplanation": "observed", "evidenceRefs": []string{shot}}
				switch condition {
				case "foreign-ref":
					decision["evidenceRefs"] = []string{"other-image"}
				case "missing-bounds":
					delete(decision, "bounds")
				case "absence-bounds":
					decision["status"] = "not_found"
				}
				raw, _ := json.Marshal(decision)
				fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, raw)
			}))
			defer server.Close()
			config := boundaryConfig(workspace, server.URL)
			_, err := g.Generate(context.Background(), workspace, "attempt", config, &Session{Started: time.Now()}, "ModelVisualGround", []string{shot}, "visible target")
			if err == nil {
				t.Fatal("unverifiable grounding accepted")
			}
			expected := int32(1)
			if calls.Load() != expected {
				t.Fatal("format retry boundary", calls.Load(), expected, err)
			}
		})
	}
}
