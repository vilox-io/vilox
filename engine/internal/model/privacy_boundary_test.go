package model

import (
	"bytes"
	"context"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func boundaryBudget() Budget {
	return Budget{MaxSteps: 5, MaxTokens: 100000, MaxOutputTokens: 100, MaxWallMs: 10000}
}
func boundaryConfig(w, endpoint string) Config {
	return Config{WorkspaceID: w, Role: "planner", Provider: "local", Endpoint: endpoint, Model: "isolated-test", Budget: boundaryBudget()}
}
func finishResponse(w http.ResponseWriter) {
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": `{"action":"finish","params":{},"publicExplanation":"checked","evidenceRefs":[]}`}}}})
}
func decide(g *Gateway, w string, c Config, refs []string, goal string) error {
	_, err := g.Decide(context.Background(), w, "test", c, &Session{Started: time.Now(), Budget: c.Budget}, "ModelAction", refs, goal)
	return err
}

func TestLocalLabelCannotSaveOrCallExternalHTTPS(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	params := map[string]any{"provider": "local", "role": "planner", "endpoint": "https://outside.invalid/v1/chat/completions", "model": "isolated-test", "budget": boundaryBudget()}
	if _, err := g.Configure(ctx, w, params); err == nil {
		t.Fatal("local label accepted an external HTTPS destination")
	}
	c := boundaryConfig(w, "https://outside.invalid/v1/chat/completions")
	session := &Session{Started: time.Now(), Budget: c.Budget}
	if _, err := g.Decide(ctx, w, "test", c, session, "ModelAction", nil, "goal"); err == nil || session.Calls != 0 {
		t.Fatal("legacy configuration reached network admission", err)
	}
}

func TestActualLoopbackHTTPAndVerifiedHTTPSStillWork(t *testing.T) {
	for _, tlsServer := range []bool{false, true} {
		t.Run(map[bool]string{false: "HTTP", true: "HTTPS"}[tlsServer], func(t *testing.T) {
			g, w := setupModel(t)
			var calls atomic.Int32
			handler := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { calls.Add(1); finishResponse(rw) })
			var server *httptest.Server
			if tlsServer {
				server = httptest.NewTLSServer(handler)
				g.tlsRoots = x509.NewCertPool()
				g.tlsRoots.AddCert(server.Certificate())
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()
			c := boundaryConfig(w, server.URL)
			if err := decide(g, w, c, nil, "read-only isolated model fixture"); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatal("legitimate loopback call failed or repeated", calls.Load())
			}
		})
	}
}

type changingResolver struct {
	mu      sync.Mutex
	calls   int
	answers [][]net.IPAddr
}

func (r *changingResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := r.calls
	r.calls++
	if index >= len(r.answers) {
		index = len(r.answers) - 1
	}
	return r.answers[index], nil
}

func TestLocalDialRefusesAnyNonLoopbackResolutionAndRebinding(t *testing.T) {
	g, w := setupModel(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { calls.Add(1); finishResponse(rw) }))
	defer server.Close()
	endpoint := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	g.resolver = &changingResolver{answers: [][]net.IPAddr{{{IP: net.ParseIP("127.0.0.1")}}, {{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("192.0.2.2")}}}}
	config, err := g.Configure(context.Background(), w, map[string]any{"provider": "local", "role": "planner", "endpoint": endpoint, "model": "isolated-test", "budget": boundaryBudget()})
	if err != nil {
		t.Fatal(err)
	}
	if err = decide(g, w, config, nil, "goal"); err == nil {
		t.Fatal("DNS changed to a mixed external answer but dial succeeded")
	}
	if calls.Load() != 0 {
		t.Fatal("one allowed DNS address bypassed an external address in the same resolution")
	}
}

func TestLocalModelRedirectAndEnvironmentProxyNeverForward(t *testing.T) {
	g, w := setupModel(t)
	var forwarded atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Add(1); finishResponse(w) }))
	defer other.Close()
	t.Setenv("HTTP_PROXY", other.URL)
	t.Setenv("HTTPS_PROXY", other.URL)
	t.Setenv("ALL_PROXY", other.URL)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	if err := decide(g, w, boundaryConfig(w, server.URL), nil, "goal"); err == nil {
		t.Fatal("redirect was treated as a model response")
	}
	if calls.Load() != 1 || forwarded.Load() != 0 {
		t.Fatal("redirect or environment proxy received data", calls.Load(), forwarded.Load())
	}
}

func modelCapture(t *testing.T, g *Gateway, w, text string) (string, string) {
	t.Helper()
	ctx := context.Background()
	pc, err := g.Evidence.PrivacyContext(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.White)
		}
	}
	var pngBytes bytes.Buffer
	_ = png.Encode(&pngBytes, img)
	nodes := []contracts.UINode{{NodeID: "1", ID: "label", Text: text, Bounds: []int64{2, 2, 12, 12}, Children: []contracts.UINode{}}}
	capture, err := pc.MaskCapture(nodes, nodes, pngBytes.Bytes(), true, "android", "dev.vilox.fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := g.Evidence.PutCaptured(ctx, w, "tree", capture)
	if err != nil {
		t.Fatal(err)
	}
	shot, err := g.Evidence.PutCaptured(ctx, w, "screenshot", capture)
	if err != nil {
		t.Fatal(err)
	}
	return tree.EvidenceID, shot.EvidenceID
}

func TestFreshPrivacyMasksRegisteredSecretBeforeAnyInputOrModelCall(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	secret := `declared-before-host-start-4291"\value`
	_ = g.Privacy.Keys.Set("secret/token", []byte(secret))
	project := contracts.Workspace{WorkspaceID: w, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only", "secretRefs": []any{"keychain:vilox/token"}}, Privacy: map[string]any{}}
	if err := g.Store.Put(ctx, "workspace", w, w, project); err != nil {
		t.Fatal(err)
	}
	g.Privacy = privacy.New(g.Privacy.Keys)
	g.Evidence.Privacy = g.Privacy
	tree, shot := modelCapture(t, g, w, secret)
	var requests atomic.Int32
	var mu sync.Mutex
	payload := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		payload = string(body)
		mu.Unlock()
		finishResponse(w)
	}))
	defer server.Close()
	if err := decide(g, w, boundaryConfig(w, server.URL), []string{tree, shot}, "goal containing "+secret); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	sent := payload
	mu.Unlock()
	if requests.Load() != 1 || strings.Contains(sent, "declared-before-host-start-4291") {
		t.Fatal("new host leaked a registered secret or sent extra requests")
	}
}

func TestCurrentForbiddenAppPolicyRevokesEarlierCaptureBeforeHTTP(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	project := contracts.Workspace{WorkspaceID: w, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only"}, Privacy: map[string]any{}}
	_ = g.Store.Put(ctx, "workspace", w, w, project)
	tree, shot := modelCapture(t, g, w, "ordinary")
	project.Policy["forbiddenModelApps"] = []any{"dev.vilox.fixture"}
	_ = g.Store.Put(ctx, "workspace", w, w, project)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); finishResponse(w) }))
	defer server.Close()
	if err := decide(g, w, boundaryConfig(w, server.URL), []string{tree, shot}, "goal"); err == nil {
		t.Fatal("old ModelAllowed bypassed current forbidden app")
	}
	if calls.Load() != 0 {
		t.Fatal("forbidden capture was sent before policy denial")
	}
}

func TestPolicyRevocationStopsFormatRetryWithoutAnotherRequest(t *testing.T) {
	g, w := setupModel(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		project := contracts.Workspace{WorkspaceID: w, Policy: map[string]any{"modelEgress": "local-only", "forbiddenModelApps": []string{"dev.vilox.fixture"}}, Privacy: map[string]any{}}
		if err := g.Store.Put(context.Background(), "workspace", w, w, project); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "invalid format"}}}})
	}))
	defer server.Close()
	if err := decide(g, w, boundaryConfig(w, server.URL), nil, "goal"); err == nil {
		t.Fatal("policy change ignored")
	}
	if calls.Load() != 1 {
		t.Fatal("format retry sent another request after policy changed", calls.Load())
	}
}

func TestLatestLocalOnlyPolicyBlocksPreviouslySavedRemoteConfig(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	c, err := g.Configure(ctx, w, map[string]any{"provider": "openai", "role": "planner", "endpoint": "https://outside.invalid/v1/chat/completions", "model": "isolated-test", "budget": boundaryBudget()})
	if err != nil {
		t.Fatal(err)
	}
	project := contracts.Workspace{WorkspaceID: w, Policy: map[string]any{"modelEgress": "local-only"}, Privacy: map[string]any{}}
	if err = g.Store.Put(ctx, "workspace", w, w, project); err != nil {
		t.Fatal(err)
	}
	session := &Session{Started: time.Now(), Budget: c.Budget}
	if _, err = g.Decide(ctx, w, "test", c, session, "ModelAction", nil, "goal"); err == nil || session.Calls != 0 {
		t.Fatal("saved remote config bypassed the current local-only network boundary", err)
	}
}

type denyingModelKeys struct{ privacy.KeyStore }

func (denyingModelKeys) Get(string) ([]byte, error) {
	return nil, errors.New("denied isolated key access")
}
func TestDeniedWorkspaceKeyStopsModelBeforeHTTP(t *testing.T) {
	g, w := setupModel(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); finishResponse(w) }))
	defer server.Close()
	g.Privacy = privacy.New(denyingModelKeys{KeyStore: g.Privacy.Keys})
	g.Evidence.Privacy = g.Privacy
	if err := decide(g, w, boundaryConfig(w, server.URL), nil, "goal"); err == nil {
		t.Fatal("Keychain denial became an empty privacy policy")
	}
	if calls.Load() != 0 {
		t.Fatal("request escaped before fail-closed key handling")
	}
}
