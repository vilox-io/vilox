package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func policyStore(t *testing.T) (*Store, contracts.Workspace, *privacy.MemoryKeys) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"fake": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only"}, Privacy: map[string]any{}}
	if err = db.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	keys := privacy.NewMemoryKeys()
	ev, err := New(db, privacy.New(keys))
	if err != nil {
		t.Fatal(err)
	}
	return ev, w, keys
}
func policyCapture(t *testing.T, ev *Store) *privacy.Capture {
	t.Helper()
	pc, err := ev.PrivacyContext(context.Background(), "w")
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.White)
		}
	}
	var raw bytes.Buffer
	_ = png.Encode(&raw, img)
	tree := []contracts.UINode{{NodeID: "1", ID: "label", Text: "ordinary visible label", Bounds: []int64{2, 2, 12, 12}, Children: []contracts.UINode{}}}
	capture, err := pc.MaskCapture(tree, tree, raw.Bytes(), true, "fake", "dev.vilox.fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	return capture
}

func TestCapturePolicyChangesCannotPersistOrReauthorizeOldPixels(t *testing.T) {
	ctx := context.Background()
	ev, w, _ := policyStore(t)
	capture := policyCapture(t, ev)
	shot, err := ev.PutCaptured(ctx, "w", "screenshot", capture)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = ev.Read(ctx, shot.EvidenceID, "w", "viewer", false); err != nil {
		t.Fatal(err)
	}
	w.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "label"}}
	if err = ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if _, err = ev.PutCaptured(ctx, "w", "tree", capture); err == nil {
		t.Fatal("capture was persisted under a different masking policy")
	}
	if _, _, err = ev.Read(ctx, shot.EvidenceID, "w", "viewer", false); err == nil {
		t.Fatal("old pixels bypassed changed masking policy")
	}
	pc, err := ev.PrivacyContext(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = ev.ReadModel(ctx, shot.EvidenceID, "w", pc); err == nil {
		t.Fatal("old screenshot kept permanent model permission")
	}
	fresh := policyCapture(t, ev)
	if _, err = ev.PutCaptured(ctx, "w", "screenshot", fresh); err != nil {
		t.Fatal("freshly masked capture refused", err)
	}
}

type hookKeys struct {
	privacy.KeyStore
	mu    sync.Mutex
	reads int
	hook  func()
}

func (k *hookKeys) Get(name string) ([]byte, error) {
	value, err := k.KeyStore.Get(name)
	var hook func()
	k.mu.Lock()
	if name == "workspace/w" {
		k.reads++
		if k.reads == 2 {
			hook = k.hook
			k.hook = nil
		}
	}
	k.mu.Unlock()
	if hook != nil {
		hook()
	}
	return value, err
}

func TestEvidenceRevisionGuardRejectsPolicyRaceAtomically(t *testing.T) {
	ctx := context.Background()
	ev, w, keys := policyStore(t)
	capture := policyCapture(t, ev)
	hooked := &hookKeys{KeyStore: keys, hook: func() {
		w.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "label"}}
		if err := ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
			t.Error(err)
		}
	}}
	ev.Privacy = privacy.New(hooked)
	if _, err := ev.PutCaptured(ctx, "w", "screenshot", capture); !errors.Is(err, store.ErrConflict) {
		t.Fatal("policy changed after validation but commit was accepted", err)
	}
	for _, kind := range []string{"evidence", "evidence_policy"} {
		rows, err := ev.DB.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatalf("partial %s survived transaction: %d %v", kind, len(rows), err)
		}
	}
	if err := ev.DB.DispatchError(); err != nil {
		t.Fatal("legitimate privacy conflict poisoned host", err)
	}
	objects, err := filepath.Glob(filepath.Join(ev.DB.Root, "objects", "*", "*"))
	if err != nil || len(objects) != 0 {
		t.Fatal("failed policy commit left a new unreferenced object", len(objects), err)
	}
}

func TestLegacyTextReadAndExportLoadLatestSecretsWithoutWarmup(t *testing.T) {
	ctx := context.Background()
	ev, w, keys := policyStore(t)
	secret := `new-persisted-token-2394"\value`
	_ = keys.Set("secret/token", []byte(secret))
	w.Policy["secretRefs"] = []any{"keychain:vilox/token"}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	// This object represents text indexed by the old host before the boundary
	// fix. The current read returns a derived view; original indexed facts stay.
	data := []byte("prefix " + secret + " suffix")
	hash := privacy.Hash(data)
	dir := filepath.Join(ev.DB.Root, "objects", hash[:2])
	_ = os.MkdirAll(dir, 0700)
	_ = os.WriteFile(filepath.Join(dir, hash), data, 0600)
	item := contracts.EvidenceItem{EvidenceID: "ev_legacy", WorkspaceID: "w", Kind: "tree", Hash: hash, Size: strconv.Itoa(len(data)), Availability: "available", Mask: "masked", ModelAllowed: true}
	if err := ev.DB.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
		t.Fatal(err)
	}
	ev.Privacy = privacy.New(keys)
	view, derived, err := ev.Read(ctx, item.EvidenceID, "w", "viewer", false)
	if err != nil || bytes.Contains(view, []byte(secret)) || derived.Hash != privacy.Hash(view) {
		t.Fatal("fresh secret not applied at read boundary", err)
	}
	var original contracts.EvidenceItem
	_, _ = ev.DB.Get(ctx, "evidence", item.EvidenceID, &original)
	if original.Hash != hash {
		t.Fatal("sealed original evidence identity was rewritten")
	}
	pc, err := ev.PrivacyContext(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = ev.ReadModel(ctx, item.EvidenceID, "w", pc); err == nil {
		t.Fatal("legacy ModelAllowed boolean authorized missing capture proof")
	}
	archive, err := ev.Export(ctx, "w", "run", "viewer", "share", map[string]any{"evidence": []string{item.EvidenceID}, "note": secret}, "")
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		r.Close()
		if bytes.Contains(body, []byte(secret)) {
			t.Fatal("known secret leaked into exported view", file.Name)
		}
	}
}

func TestEvidenceRequiresExistingWorkspaceAndCurrentKeyAccess(t *testing.T) {
	ctx := context.Background()
	ev, w, _ := policyStore(t)
	if _, err := ev.Put(ctx, "unknown", "tree", []byte("text"), false, "masked"); err == nil {
		t.Fatal("unknown workspace got a privacy default")
	}
	w.Policy["secretRefs"] = []string{"keychain:vilox/unavailable"}
	_ = ev.DB.Put(ctx, "workspace", "w", "w", w)
	if _, err := ev.Put(ctx, "w", "tree", []byte("text"), false, "masked"); err == nil {
		t.Fatal("missing secret was treated as no sensitive content")
	}
}

func TestModelPolicyProofDeniesChangedAppAllowlistAndForbiddenSelectors(t *testing.T) {
	for _, which := range []string{"forbidden app", "allowed app", "forbidden selector"} {
		t.Run(which, func(t *testing.T) {
			ctx := context.Background()
			ev, w, _ := policyStore(t)
			capture := policyCapture(t, ev)
			item, err := ev.PutCaptured(ctx, "w", "tree", capture)
			if err != nil {
				t.Fatal(err)
			}
			switch which {
			case "forbidden app":
				w.Policy["forbiddenModelApps"] = []string{"dev.vilox.fixture"}
			case "allowed app":
				w.Apps["fake"] = "dev.vilox.other"
			case "forbidden selector":
				w.Privacy["forbiddenModelSelectors"] = []any{map[string]any{"id": "label"}}
			}
			if err = ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
				t.Fatal(err)
			}
			pc, err := ev.PrivacyContext(ctx, "w")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = ev.ReadModel(ctx, item.EvidenceID, "w", pc); err == nil {
				t.Fatal("current policy change did not revoke old proof")
			}
		})
	}
}

func TestCurrentHeaderPolicyRedactsLegacyFlowMetadata(t *testing.T) {
	ctx := context.Background()
	ev, w, _ := policyStore(t)
	w.Privacy["sensitiveHeaders"] = []string{"X-Private-Account"}
	_ = ev.DB.Put(ctx, "workspace", "w", "w", w)
	item, err := ev.Put(ctx, "w", "network_flow", []byte(`{"requestHeaders":{"x-private-account":"fake-private-9841","User-Agent":"ordinary"}}`), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := ev.Read(ctx, item.EvidenceID, "w", "viewer", false)
	if err != nil || strings.Contains(string(data), "fake-private-9841") {
		t.Fatal("workspace header bypassed evidence persistence", err)
	}
}
