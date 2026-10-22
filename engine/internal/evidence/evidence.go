package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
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
	Privacy   *privacy.Privacy
	mu        *sync.Mutex
	refs      map[string]int
	publisher *publisher
}

func New(s *store.Store, p *privacy.Privacy) (*Store, error) {
	state := s.EvidenceState()
	result := &Store{DB: s, Privacy: p, mu: &state.Gate, refs: state.Leases}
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
func (s *Store) Put(ctx context.Context, workspace, kind string, b []byte, sensitive bool, mask string) (contracts.EvidenceItem, error) {
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, err
	}
	// Image bytes can only be declared masked by the capture mechanism.
	if kind == "screenshot" {
		sensitive = true
		mask = "mask_unreliable"
	}
	return s.put(ctx, workspace, kind, b, sensitive, mask, pc, revision, nil, false)
}

// PutPinned publishes and pins under one gate. A multi-step producer owns this
// pin until its durable parent reference and every producer have settled.
func (s *Store) PutPinned(ctx context.Context, workspace, kind string, b []byte, sensitive bool, mask string) (contracts.EvidenceItem, func(), error) {
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	if kind == "screenshot" {
		sensitive = true
		mask = "mask_unreliable"
	}
	return s.putOwned(ctx, workspace, kind, b, sensitive, mask, pc, revision, nil, false, true)
}
func (s *Store) put(ctx context.Context, workspace, kind string, b []byte, sensitive bool, mask string, pc *privacy.Context, revision int64, capture *privacy.Capture, flow bool) (contracts.EvidenceItem, error) {
	item, _, err := s.putOwned(ctx, workspace, kind, b, sensitive, mask, pc, revision, capture, flow, false)
	return item, err
}
func (s *Store) putOwned(ctx context.Context, workspace, kind string, body []byte, sensitive bool, mask string, pc *privacy.Context, revision int64, capture *privacy.Capture, flow, pinned bool) (contracts.EvidenceItem, func(), error) {
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: kind, Body: body, Sensitive: sensitive, Mask: mask}, capture: capture, flow: flow}}, pc, revision, pinned, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}

// ReadOwned transfers the returned bytes and their copy reservation to the
// consumer. Success always returns an idempotent release; call it only after
// serialization/write/use of data is finished. Every error releases internally
// and returns no release. This reserves retained work, not total process heap.
func (s *Store) ReadOwned(ctx context.Context, id, workspace, actor string, raw bool) ([]byte, contracts.EvidenceItem, func(), error) {
	pc, _, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, contracts.EvidenceItem{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readOwned(ctx, id, workspace, actor, raw, pc, false)
}
func (s *Store) readOwned(ctx context.Context, id, workspace, actor string, raw bool, pc *privacy.Context, model bool) ([]byte, contracts.EvidenceItem, func(), error) {
	var i contracts.EvidenceItem
	_, err := s.DB.Get(ctx, "evidence", id, &i)
	if err != nil {
		return nil, i, nil, err
	}
	if i.WorkspaceID != workspace {
		return nil, i, nil, errors.New("FORBIDDEN")
	}
	if i.Sensitive && !raw {
		return nil, i, nil, errors.New("RAW_SCOPE_REQUIRED")
	}
	if !raw && (model || i.Kind == "screenshot") {
		if err = s.checkPolicy(ctx, i, pc, model); err != nil {
			return nil, i, nil, err
		}
	}
	if i.Availability != "available" {
		return nil, i, nil, errors.New("ARTIFACT_" + strings.ToUpper(i.Availability))
	}
	if len(i.Hash) != 64 {
		return nil, i, nil, errors.New("corrupt object identity")
	}
	size, err := strconv.ParseInt(i.Size, 10, 64)
	if err != nil || size < 0 {
		return nil, i, nil, errors.New("EVIDENCE_SIZE_INVALID")
	}
	copies := int64(3)
	if !raw && !i.Sensitive && i.Kind != "screenshot" {
		copies = 14 // driver + Scan plus a fresh one-pass redaction bound.
	}
	releaseMemory, err := s.reserveRead(i.WorkspaceID, size, copies)
	if err != nil {
		return nil, i, nil, err
	}
	owned := false
	defer func() {
		if !owned {
			releaseMemory()
		}
	}()
	b, err := s.DB.ReadEvidenceObject(ctx, i.Hash, size)
	if err != nil {
		return nil, i, nil, err
	}
	if privacy.Hash(b) != i.Hash {
		return nil, i, nil, errors.New("OBJECT_HASH_MISMATCH")
	}
	if i.Encrypted {
		k, e := s.Privacy.WorkspaceKey(workspace)
		if e != nil {
			return nil, i, nil, e
		}
		b, err = privacy.Decrypt(k, b, []byte(workspace+":"+i.Kind))
		if err != nil {
			return nil, i, nil, err
		}
	}
	if raw {
		if err = s.DB.Append(ctx, workspace, "evidence.raw_read", id, map[string]any{"actor": actor}); err != nil {
			return nil, i, nil, err
		}
	}
	current, _, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, i, nil, err
	}
	if !raw && (model || i.Kind == "screenshot") {
		if err = s.checkPolicy(ctx, i, current, model); err != nil {
			return nil, i, nil, err
		}
	}
	if !raw && i.Kind != "screenshot" {
		redacted := s.redactReadData(ctx, i, b, current)
		if !bytes.Equal(b, redacted) {
			i.RedactedFrom = "sha256:" + i.Hash
			i.Hash = privacy.Hash(redacted)
			i.Size = strconv.Itoa(len(redacted))
			b = redacted
		}
	}
	owned = true
	return b, i, releaseMemory, nil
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
func (s *Store) writeExport(ctx context.Context, workspace, runID, actor, profile string, report any, rawPlanID string, file *os.File) error {
	if profile != "share" && profile != "full" {
		return errors.New("invalid export profile")
	}
	pc, e := s.PrivacyContext(ctx, workspace)
	if e != nil {
		return e
	}
	b, e := s.exportReport(report, pc)
	if e != nil {
		return e
	}
	var generic any
	if e = contracts.DecodeJSON(b, &generic); e != nil {
		return e
	}
	refs := map[string]bool{}
	findRefs(generic, refs)
	rawObjects := map[string]bool{}
	var rawPlan RawExportPlan
	if profile == "full" {
		if rawPlanID == "" {
			return errors.New("RAW_EXPORT_CONFIRMATION_REQUIRED")
		}
		rawPlan, e = s.claimRawExport(ctx, workspace, runID, actor, rawPlanID, pc.Fingerprint(), refs)
		if e != nil {
			return e
		}
		for _, id := range rawExportIDs(rawPlan) {
			rawObjects[id] = true
		}
	} else if rawPlanID != "" {
		return errors.New("RAW_EXPORT_PLAN_REQUIRES_FULL_PROFILE")
	}

	z := zip.NewWriter(&archiveWriter{ctx: ctx, file: file})
	entries := map[string]string{}
	write := func(name string, b []byte) error {
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		if _, err = w.Write(b); err == nil {
			entries[name] = privacy.Hash(b)
		}
		return err
	}
	if e = write("report.json", b); e != nil {
		return e
	}
	rows, e := s.DB.List(ctx, "evidence", workspace)
	if e != nil {
		return e
	}
	releases := []func(){}
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for _, r := range rows {
		var item contracts.EvidenceItem
		if e = contracts.DecodeJSON(r, &item); e != nil {
			return e
		}
		if !refs[item.EvidenceID] || item.Availability != "available" || item.Sensitive && !rawObjects[item.EvidenceID] {
			continue
		}
		if item.Mask == "mask_unreliable" && !rawObjects[item.EvidenceID] {
			continue
		}
		release := s.Lease(item.EvidenceID)
		releases = append(releases, release)
		data, _, releaseRead, err := s.ReadOwned(ctx, item.EvidenceID, workspace, actor, item.Sensitive)
		if err != nil {
			return err
		}
		if err := func() error {
			defer releaseRead()
			if item.Kind != "screenshot" && !rawObjects[item.EvidenceID] {
				current, e := s.PrivacyContext(ctx, workspace)
				if e != nil {
					return e
				}
				data = s.redactReadData(ctx, item, data, current)
			}
			return write("evidence/"+item.EvidenceID, data)
		}(); err != nil {
			return err
		}
	}
	if e = write("index.html", offlineReportHTML(b, entries)); e != nil {
		return e
	}
	manifest, _ := json.MarshalIndent(map[string]any{"runId": runID, "profile": profile, "sealedAt": store.Now(), "objects": entries, "rawExportPlanId": rawPlan.PlanID, "rawEvidenceIds": rawExportIDs(rawPlan), "notice": "Known policy objects processed; explicitly confirmed raw objects contain original sensitive data."}, "", "  ")
	if e = write("manifest.json", manifest); e != nil {
		return e
	}
	if e = z.Close(); e != nil {
		return e
	}
	if e = file.Sync(); e != nil {
		return e
	}
	current, revision, e := s.preparePrivacy(ctx, workspace)
	if e != nil {
		return e
	}
	if current.Fingerprint() != pc.Fingerprint() {
		return errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	archiveHash, e := hashArchiveFile(file)
	if e != nil {
		return e
	}
	if e = s.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "audit", ID: store.ID("audit"), Workspace: workspace, Value: map[string]any{"event": "report.export", "subject": runID, "at": store.Now(), "data": map[string]any{"actor": actor, "profile": profile, "archiveHash": archiveHash, "rawExportPlanId": rawPlan.PlanID, "rawEvidenceIds": rawExportIDs(rawPlan)}}}}, "report.export", runID, map[string]any{"actor": actor, "profile": profile}); e != nil {
		return e
	}
	return nil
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

func (s *Store) exportReport(report any, pc *privacy.Context) ([]byte, error) {
	raw, e := json.Marshal(report)
	if e != nil {
		return nil, e
	}
	var original map[string]any
	if e = contracts.DecodeJSON(raw, &original); e != nil {
		return nil, e
	}
	if encoded, ok := original["sealedPayloadBase64"].(string); ok {
		payload, e := base64.StdEncoding.DecodeString(encoded)
		if e != nil {
			return nil, e
		}
		expected, _ := original["manifestHash"].(string)
		if privacy.Hash(payload) != expected {
			return nil, errors.New("SEALED_REPORT_HASH_MISMATCH")
		}
		var value map[string]any
		if e = contracts.DecodeJSON(payload, &value); e != nil {
			return nil, e
		}
		redacted := pc.RedactReport(value)
		sealed, e := json.Marshal(redacted)
		if e != nil {
			return nil, e
		}
		exported := redacted
		exported["sourceManifestHash"] = expected
		exported["manifestHash"] = privacy.Hash(sealed)
		exported["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(sealed)
		exported["exportRedactedAt"] = store.Now()
		return json.Marshal(exported)
	}
	return json.Marshal(pc.RedactValue(original))
}
