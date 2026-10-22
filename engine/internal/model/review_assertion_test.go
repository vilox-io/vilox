package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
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

func TestModelReviewRejectsChangedOraclePromptBeforeProvider(t *testing.T) {
	for _, secret := range []string{"matcher", "negated", strings.Repeat("a", 64)} {
		t.Run(secret[:7], func(t *testing.T) {
			g, w := setupModel(t)
			ctx := context.Background()
			_ = g.Privacy.Keys.Set("secret/collision", []byte(secret))
			project := contracts.Workspace{WorkspaceID: w, Policy: map[string]any{"modelEgress": "masked-only", "secretRefs": []string{"keychain:vilox/collision"}}, Privacy: map[string]any{}}
			if err := g.Store.Put(ctx, "workspace", w, w, project); err != nil {
				t.Fatal(err)
			}
			pc, err := g.Evidence.PrivacyContext(ctx, w)
			if err != nil {
				t.Fatal(err)
			}
			goal := `Executed assertion: {"ui":{"matcher":"text"},"web":{"negated":true},"visual":{"hash":"` + strings.Repeat("a", 64) + `"}}`
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { calls.Add(1); finishResponse(rw) }))
			defer server.Close()
			c := boundaryConfig(w, server.URL)
			session := &Session{Started: time.Now(), Budget: c.Budget}
			_, err = g.Review(ctx, w, "attempt", c, session, nil, goal, pc.Fingerprint())
			if err == nil || err.Error() != "MODEL_REVIEW_PROMPT_PRIVACY_CONFLICT" || calls.Load() != 0 || session.Calls != 0 {
				t.Fatal("oracle changed or provider invoked", err, calls.Load(), session.Calls)
			}
			// Other decision paths retain normal redaction instead of rejecting a goal.
			if err = decide(g, w, c, nil, "ordinary goal containing "+secret); err != nil || calls.Load() != 1 {
				t.Fatal("ordinary decision changed", err, calls.Load())
			}
		})
	}
}

func TestModelReviewRequiresUnchangedPrivacyFingerprintBeforeProvider(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	pc, err := g.Evidence.PrivacyContext(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	c := boundaryConfig(w, "http://127.0.0.1:1")
	for _, fingerprint := range []string{"", strings.Repeat("a", 64)} {
		session := &Session{Started: time.Now(), Budget: c.Budget}
		_, err = g.Review(ctx, w, "attempt", c, session, nil, "exact oracle", fingerprint)
		expected := "MODEL_PRIVACY_POLICY_CHANGED"
		if fingerprint == "" {
			expected = "REVIEW_ASSERTION_UNAVAILABLE"
		}
		if err == nil || err.Error() != expected || session.Calls != 0 {
			t.Fatal(err, session.Calls)
		}
	}
	project := contracts.Workspace{WorkspaceID: w, Policy: map[string]any{"modelEgress": "deny"}, Privacy: map[string]any{}}
	if err = g.Store.Put(ctx, "workspace", w, w, project); err != nil {
		t.Fatal(err)
	}
	session := &Session{Started: time.Now(), Budget: c.Budget}
	if _, err = g.Review(ctx, w, "attempt", c, session, nil, "exact oracle", pc.Fingerprint()); err == nil || session.Calls != 0 {
		t.Fatal("revoked context accepted", err, session.Calls)
	}
}

func TestModelReviewScreenshotMetadataBindsExpectedAndActualImages(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	project := contracts.Workspace{WorkspaceID: w, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only"}, Privacy: map[string]any{}}
	if err := g.Store.Put(ctx, "workspace", w, w, project); err != nil {
		t.Fatal(err)
	}
	baseline := reviewScreenshot(t, g, w, color.White)
	actual := reviewScreenshot(t, g, w, color.Black)
	pc, err := g.Evidence.PrivacyContext(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for _, id := range []string{baseline, actual} {
		b, item, release, err := g.Evidence.ReadModelOwned(ctx, id, w, pc)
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
	if _, err = g.Review(ctx, w, "attempt", c, session, []string{actual, baseline}, goal, pc.Fingerprint()); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func reviewScreenshot(t *testing.T, g *Gateway, w string, fill color.Color) string {
	t.Helper()
	ctx := context.Background()
	pc, err := g.Evidence.PrivacyContext(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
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
	capture, err := pc.MaskCapture(nodes, nodes, pngValue.Bytes(), true, "android", "dev.vilox.fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	item, err := g.Evidence.PutCaptured(ctx, w, "screenshot", capture)
	if err != nil {
		t.Fatal(err)
	}
	return item.EvidenceID
}
