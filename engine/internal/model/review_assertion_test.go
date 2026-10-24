package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestModelReviewScreenshotMetadataBindsExpectedAndActualImages(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	project := contracts.Workspace{WorkspaceID: w, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only"}, Evidence: map[string]any{}}
	if err := g.Store.Put(ctx, "workspace", w, w, project); err != nil {
		t.Fatal(err)
	}
	baseline := reviewScreenshot(t, g, w, color.White)
	actual := reviewScreenshot(t, g, w, color.Black)
	var err error
	hashes := map[string]string{}
	for _, id := range []string{baseline, actual} {
		b, item, release, err := g.Evidence.ReadModelOwned(ctx, id, w)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != item.Hash {
			t.Fatal("bad stored fixture")
		}
		hashes[id] = item.Hash
		release()
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var parts []struct {
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if err := json.Unmarshal(request.Messages[1].Content, &parts); err != nil {
			t.Error(err)
			return
		}
		var entries []map[string]any
		if len(parts) != 3 || json.Unmarshal([]byte(parts[0].Text), &entries) != nil {
			t.Error("missing exact image mapping")
			return
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			if entry["kind"] != "screenshot" {
				continue
			}
			id, _ := entry["evidenceRef"].(string)
			index, ok := entry["imageIndex"].(float64)
			if !ok || index < 0 || index >= 2 || entry["hash"] != hashes[id] {
				t.Error("unbound screenshot metadata", entry)
				continue
			}
			body, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(parts[int(index)+1].ImageURL.URL, "data:image/png;base64,"))
			sum := sha256.Sum256(body)
			if err != nil || hex.EncodeToString(sum[:]) != hashes[id] {
				t.Error("reference does not identify supplied image", id)
			}
			seen[id] = true
		}
		if !seen[baseline] || !seen[actual] || baseline == actual {
			t.Error("expected and actual refs not independently mapped", seen)
		}
		output, _ := json.Marshal(map[string]any{"status": "unverified", "publicExplanation": "explicit image identities checked", "evidenceRefs": []string{baseline, actual}})
		_ = json.NewEncoder(rw).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(output)}}}})
	}))
	defer server.Close()
	c := boundaryConfig(w, server.URL)
	session := &Session{Started: time.Now(), Budget: c.Budget}
	goal := "Expected baseline evidenceId=" + baseline + " hash=" + hashes[baseline] + "; actual evidenceId=" + actual
	// Deliberately reverse the baseline/actual list: the refs, hashes and indices identify each image.
	if _, err = g.Review(ctx, w, "attempt", c, session, []string{actual, baseline}, goal); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func reviewScreenshot(t *testing.T, g *Gateway, w string, fill color.Color) string {
	t.Helper()
	ctx := context.Background()
	var err error
	imageValue := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			imageValue.Set(x, y, fill)
		}
	}
	var pngValue bytes.Buffer
	if err = png.Encode(&pngValue, imageValue); err != nil {
		t.Fatal(err)
	}
	nodes := []contracts.UINode{{NodeID: "1", ID: "public-title", Text: "public", Bounds: []int64{2, 2, 12, 12}, Children: []contracts.UINode{}}}
	capture := &evidence.Capture{Tree: nodes, Screenshot: pngValue.Bytes(), Platform: "android", AppContext: "dev.vilox.fixture", CaptureSeq: "1"}
	item, err := g.Evidence.PutCaptured(ctx, w, "screenshot", capture)
	if err != nil {
		t.Fatal(err)
	}
	return item.EvidenceID
}
