package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
)

func evidenceFixture(t *testing.T) (*Store, contracts.Workspace) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err = db.Put(context.Background(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	result, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return result, workspace
}

func exportFixture(t *testing.T) (*Store, map[string]any, []contracts.EvidenceItem) {
	t.Helper()
	result, _ := evidenceFixture(t)
	items := []contracts.EvidenceItem{}
	for _, body := range []string{"raw-one", "raw-two"} {
		item, err := result.Put(context.Background(), "w", "response_body", []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	return result, map[string]any{"evidence": []string{items[0].EvidenceID, items[1].EvidenceID}}, items
}

func testCapture(t *testing.T) *Capture {
	t.Helper()
	frame := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			frame.Set(x, y, color.White)
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, frame); err != nil {
		t.Fatal(err)
	}
	return &Capture{Tree: []contracts.UINode{{NodeID: "1", ID: "label", Text: "password=unchanged", Bounds: []int64{2, 2, 12, 12}, Children: []contracts.UINode{}}}, Screenshot: raw.Bytes(), Platform: "android", AppContext: "dev.vilox.fixture", CaptureSeq: "1"}
}

func TestOriginalTextBinaryAndPixelsSurviveStorageReadModelAndExport(t *testing.T) {
	s, _ := evidenceFixture(t)
	ctx := context.Background()
	sources := map[string][]byte{
		"author_note":   []byte("Token=abc Cookie=session password=原始值 [redacted]"),
		"response_body": {0, 1, 2, 0xff, '\n', '\r', '"', '\\'},
	}
	refs := []string{}
	originals := map[string][]byte{}
	for kind, source := range sources {
		item, err := s.Put(ctx, "w", kind, source)
		if err != nil {
			t.Fatal(err)
		}
		if item.Hash != contentHash(source) {
			t.Fatal("source hash changed", item)
		}
		refs = append(refs, item.EvidenceID)
		originals[item.EvidenceID] = source
	}
	capture := testCapture(t)
	for _, kind := range []string{"screenshot", "tree"} {
		item, err := s.PutCaptured(ctx, "w", kind, capture)
		if err != nil {
			t.Fatal(err)
		}
		source := capture.Screenshot
		if kind == "tree" {
			source, err = json.Marshal(capture.Tree)
			if err != nil {
				t.Fatal(err)
			}
		}
		refs = append(refs, item.EvidenceID)
		originals[item.EvidenceID] = source
	}
	for id, original := range originals {
		body, item, done, err := s.ReadOwned(ctx, id, "w")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(body, original) || item.Hash != contentHash(body) {
			t.Fatal("read changed source bytes", id)
		}
		done()
		body, _, done, err = s.ReadModelOwned(ctx, id, "w")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(body, original) {
			t.Fatal("model read changed original", id)
		}
		done()
	}
	archive, err := s.ExportDownload(ctx, "w", "run", "reader", map[string]any{"evidence": refs, "note": "Token=abc"})
	if err != nil {
		t.Fatal(err)
	}
	raw := archiveBytesTest(t, s, ctx, "w", "reader", archive)
	zipReader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	observed := 0
	for _, file := range zipReader.File {
		for id, source := range originals {
			if file.Name == "evidence/"+id {
				reader, err := file.Open()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(reader)
				reader.Close()
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(body, source) {
					t.Fatal("export changed source", id)
				}
				observed++
			}
		}
	}
	if observed != len(originals) {
		t.Fatal("export omitted original objects", observed)
	}
}

func TestEvidenceRequiresExistingWorkspace(t *testing.T) {
	s, _ := evidenceFixture(t)
	if _, err := s.Put(context.Background(), "unknown", "author_note", []byte("text")); err == nil {
		t.Fatal("unknown workspace accepted")
	}
}

func TestWorkspaceRevisionChangeRejectsEntirePublicationWithoutFencingNeighbors(t *testing.T) {
	s, workspace := evidenceFixture(t)
	ctx := context.Background()
	entered, proceed := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	build := func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		close(entered)
		<-proceed
		return []store.Doc{{Kind: "flow", ID: "not-published", Workspace: "w", Value: map[string]any{"value": "parent"}}}, nil, nil
	}
	go func() {
		_, release, err := s.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: []byte("original source")}}, build)
		if release != nil {
			release()
		}
		done <- err
	}()
	<-entered
	workspace.Evidence = map[string]any{"retentionDays": 14}
	updateErr := s.DB.Put(ctx, "workspace", "w", "w", workspace)
	close(proceed)
	if updateErr != nil {
		t.Fatal(updateErr)
	}
	if err := <-done; !errors.Is(err, store.ErrConflict) {
		t.Fatal("changed workspace guard accepted", err)
	}
	for _, kind := range []string{"evidence", "evidence_capture", "flow"} {
		rows, err := s.DB.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("partial publication survived", kind, len(rows), err)
		}
	}
	var objects int
	if err := s.DB.DB.QueryRowContext(ctx, "SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != 0 {
		t.Fatal("rejected publication left object", objects, err)
	}
	if err := s.DB.DispatchError(); err != nil {
		t.Fatal("scope conflict fenced neighbors", err)
	}
	if _, err := s.Put(ctx, "w", "author_note", []byte("independent source")); err != nil {
		t.Fatal(err)
	}
}

func TestSealedReportExportPreservesOriginalEnvelope(t *testing.T) {
	payload := []byte(`{"goal":"Token=original-cookie", "evidence":[], "verdict":"passed"}`)
	envelope := map[string]any{"manifestHash": contentHash(payload), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload), "goal": "Token=original-cookie"}
	expected, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := exportReport(envelope)
	if err != nil || !bytes.Equal(expected, actual) {
		t.Fatal("sealed report was rewritten", string(actual), err)
	}
	envelope["manifestHash"] = "different"
	if _, err := exportReport(envelope); err == nil {
		t.Fatal("corrupted sealed payload accepted")
	}
}

func TestFlowCaptureKeepsAllHeadersAndStoredBytes(t *testing.T) {
	s, _ := evidenceFixture(t)
	ctx := context.Background()
	flow := contracts.Flow{FlowID: "flow_original", SessionID: "session", BindingID: "binding", DeviceID: "device", Generation: "1", Method: "GET", URL: "https://api.invalid/?token=original", SourceLevel: "L2", At: store.Now(), Lifecycle: "closed", RequestHeaders: map[string]string{"Authorization": "Bearer original", "Cookie": "session=original"}}
	raw, err := json.MarshalIndent(flow, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Put(ctx, "flow", flow.FlowID, "w", json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	var original []byte
	if err := s.DB.DB.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind='flow' AND id=?", flow.FlowID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	item, err := s.PutFlow(ctx, "w", flow.FlowID)
	if err != nil {
		t.Fatal(err)
	}
	body, _, done, err := s.ReadModelOwned(ctx, item.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if !bytes.Equal(body, original) || item.Hash != contentHash(original) {
		t.Fatal("complete flow metadata changed", string(body))
	}
}
