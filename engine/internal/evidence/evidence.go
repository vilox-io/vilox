package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Store struct {
	DB        *store.Store
	mu        *sync.Mutex
	refs      map[string]int
	publisher *publisher
}

func New(s *store.Store) (*Store, error) {
	state := s.EvidenceState()
	result := &Store{DB: s, mu: &state.Gate, refs: state.Leases}
	state.Gate.Lock()
	defer state.Gate.Unlock()
	if state.Closing {
		return nil, errors.New("EVIDENCE_PUBLISHER_CLOSED")
	}
	if state.PendingObjects == nil {
		state.PendingObjects = map[string]int{}
		state.PendingWorkspaceObjects = map[string]map[string]*store.PendingEvidenceObject{}
		state.PendingWorkspaceBytes = map[string]int64{}
	}
	if state.Publisher == nil {
		result.publisher = newPublisher(s)
		state.Publisher = result.publisher
	} else {
		current, ok := state.Publisher.(*publisher)
		if !ok || current.stopping() {
			return nil, errors.New("EVIDENCE_PUBLISHER_CLOSED")
		}
		result.publisher = current
	}
	return result, nil
}
func (s *Store) Put(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error) {
	item, _, err := s.putOwned(ctx, workspace, kind, body, nil, false)
	return item, err
}

// PutPinned publishes and pins under one gate. A multi-step producer owns this
// pin until its durable parent reference and every producer have settled.
func (s *Store) PutPinned(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, func(), error) {
	return s.putOwned(ctx, workspace, kind, body, nil, true)
}
func (s *Store) putOwned(ctx context.Context, workspace, kind string, body []byte, capture *Capture, pinned bool) (contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: kind, Body: body}, capture: capture}}, revision, pinned, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}

// ReadOwned transfers the original bytes and their copy reservation to the
// consumer. Success always returns an idempotent release; call it only after
// serialization/write/use of data is finished. Every error releases internally.
func (s *Store) ReadOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, func(), error) {
	raw, item, reservation, err := s.readOwned(ctx, id, workspace)
	if err != nil {
		return nil, item, nil, err
	}
	return raw, item, reservation.release, nil
}

// DecodeOwned retains a charge for independently decoded values. The decoder
// must not retain raw or any sub-slice. SQL, Scan and decoder scratch are
// charged at the ordinary read limit until decoding has returned.
func (s *Store) DecodeOwned(ctx context.Context, id, workspace string, decode func([]byte, contracts.EvidenceItem) error) (func(), error) {
	raw, item, reservation, err := s.readOwned(ctx, id, workspace)
	if err != nil {
		return nil, err
	}
	if err = decode(raw, item); err != nil {
		reservation.release()
		return nil, err
	}
	reservation.shrink(int64(len(raw)) + evidenceReadOverhead)
	return reservation.release, nil
}

func (s *Store) readOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, *evidenceReadReservation, error) {
	if _, err := s.workspaceRevision(ctx, workspace); err != nil {
		return nil, contracts.EvidenceItem{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var item contracts.EvidenceItem
	if _, err := s.DB.GetInWorkspace(ctx, "evidence", id, workspace, &item); err != nil {
		return nil, item, nil, err
	}
	if item.WorkspaceID != workspace {
		return nil, item, nil, errors.New("FORBIDDEN")
	}
	if item.Availability != "available" {
		return nil, item, nil, errors.New("ARTIFACT_" + strings.ToUpper(item.Availability))
	}
	if len(item.Hash) != 64 {
		return nil, item, nil, errors.New("EVIDENCE_IDENTITY_INVALID")
	}
	size, err := strconv.ParseInt(item.Size, 10, 64)
	if err != nil || size < 0 {
		return nil, item, nil, errors.New("EVIDENCE_SIZE_INVALID")
	}
	reservation, err := s.reserveEvidenceRead(workspace, size, 3)
	if err != nil {
		return nil, item, nil, err
	}
	owned := false
	defer func() {
		if !owned {
			reservation.release()
		}
	}()
	body, err := s.DB.ReadEvidenceObject(ctx, item.Hash, size)
	if err != nil {
		return nil, item, nil, err
	}
	owned = true
	return body, item, reservation, nil
}
func (s *Store) pinLocked(id string) func() {
	s.refs[id]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.refs[id]--
			if s.refs[id] == 0 {
				delete(s.refs, id)
			}
		})
	}
}
func (s *Store) Lease(id string) func() { s.mu.Lock(); defer s.mu.Unlock(); return s.pinLocked(id) }

func (s *Store) Collect(ctx context.Context, workspace string, now time.Time) error {
	// Export owns ArchiveGate before it reads evidence. Never wait for that
	// gate while holding the evidence publication/retention gate.
	archiveGate := &s.DB.EvidenceState().ArchiveGate
	archiveGate.Lock()
	_, err := s.collectArchivesLocked(ctx, workspace, now)
	archiveGate.Unlock()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.makeRoom(ctx, workspace, "", 0, now, false)
}

// writeExport writes only to the file owned by a persisted creating archive.
// ExportDownload owns its descriptor, publication and failure cleanup.
func (s *Store) writeExport(ctx context.Context, workspace, runID, actor string, report any, file *os.File) error {
	body, err := exportReport(report)
	if err != nil {
		return err
	}
	supplement, err := nativeReconciliationArchive(body, workspace, runID)
	if err != nil {
		return err
	}
	var generic any
	if err = contracts.DecodeJSON(body, &generic); err != nil {
		return err
	}
	refs := map[string]bool{}
	findRefs(generic, refs)
	ruleRefs, err := reportArchiveRules(generic)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(&archiveWriter{ctx: ctx, file: file})
	entries := map[string]string{}
	write := func(name string, body []byte) error {
		target, err := archive.Create(name)
		if err != nil {
			return err
		}
		if _, err = target.Write(body); err == nil {
			entries[name] = contentHash(body)
		}
		return err
	}
	if err = write("report.json", body); err != nil {
		return err
	}
	if len(supplement) > 0 {
		if err = write("native-reconciliation.json", supplement); err != nil {
			return err
		}
	}
	rows, err := s.DB.List(ctx, "evidence", workspace)
	if err != nil {
		return err
	}
	releases := []func(){}
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for _, row := range rows {
		var item contracts.EvidenceItem
		if err = contracts.DecodeJSON(row, &item); err != nil {
			return err
		}
		if !refs[item.EvidenceID] || item.Availability != "available" {
			continue
		}
		releases = append(releases, s.Lease(item.EvidenceID))
		data, _, release, err := s.ReadOwned(ctx, item.EvidenceID, workspace)
		if err != nil {
			return err
		}
		if item.Kind == "network_flow" {
			err = ruleRefs.flow(data)
		}
		if err == nil {
			err = write("evidence/"+item.EvidenceID, data)
		}
		release()
		if err != nil {
			return err
		}
	}
	if err = s.writeArchiveRules(ctx, workspace, ruleRefs, write); err != nil {
		return err
	}
	if err = s.writeArchiveRuleSnapshots(ctx, workspace, runID, generic, ruleRefs, write); err != nil {
		return err
	}
	if err = write("index.html", offlineReportHTML(body, entries)); err != nil {
		return err
	}
	manifest, err := json.MarshalIndent(map[string]any{"runId": runID, "sealedAt": store.Now(), "objects": entries}, "", "  ")
	if err != nil {
		return err
	}
	if err = write("manifest.json", manifest); err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	hash, err := hashArchiveFile(file)
	if err != nil {
		return err
	}
	return s.DB.Batch(ctx, []store.Doc{{Kind: "audit", ID: store.ID("audit"), Workspace: workspace, Value: map[string]any{"event": "report.export", "subject": runID, "at": store.Now(), "data": map[string]any{"actor": actor, "archiveHash": hash}}}}, "report.export", runID, map[string]any{"actor": actor})
}
func findRefs(v any, refs map[string]bool) {
	switch x := v.(type) {
	case string:
		if strings.HasPrefix(x, "ev_") {
			refs[x] = true
		}
	case []any:
		for _, i := range x {
			findRefs(i, refs)
		}
	case map[string]any:
		for _, i := range x {
			findRefs(i, refs)
		}
	}
}
func hashArchiveFile(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(file, 0, info.Size())); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func SafeText(b []byte) string { return html.EscapeString(string(b)) }
func CopyLimited(w io.Writer, r io.Reader, max int64) (int64, error) {
	n, e := io.Copy(w, io.LimitReader(r, max+1))
	if n > max {
		return n, fmt.Errorf("object exceeds limit")
	}
	return n, e
}
func JSON(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		return []byte(`{"error":"unavailable"}`)
	}
	return bytes.TrimSpace(b)
}

// exportReport verifies a sealed report without rewriting its payload or identity.
func exportReport(report any) ([]byte, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	var envelope map[string]any
	if err = contracts.DecodeJSON(raw, &envelope); err != nil {
		return nil, err
	}
	if encoded, ok := envelope["sealedPayloadBase64"].(string); ok {
		payload, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, err
		}
		expected, _ := envelope["manifestHash"].(string)
		if contentHash(payload) != expected {
			return nil, errors.New("SEALED_REPORT_HASH_MISMATCH")
		}
		var value map[string]any
		if err = contracts.DecodeJSON(payload, &value); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

func contentHash(body []byte) string {
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:])
}
