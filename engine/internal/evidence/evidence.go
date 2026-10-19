package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Store struct {
	DB      *store.Store
	Privacy *privacy.Privacy
	mu      sync.Mutex
	refs    map[string]int
}

func New(s *store.Store, p *privacy.Privacy) (*Store, error) {
	if e := os.MkdirAll(filepath.Join(s.Root, "objects"), 0700); e != nil {
		return nil, e
	}
	return &Store{s, p, sync.Mutex{}, map[string]int{}}, nil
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
func (s *Store) put(ctx context.Context, workspace, kind string, b []byte, sensitive bool, mask string, pc *privacy.Context, revision int64, capture *privacy.Capture, flow bool) (contracts.EvidenceItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := contracts.EvidenceItem{EvidenceID: store.ID("ev"), WorkspaceID: workspace, Kind: kind, Sensitive: sensitive, Encrypted: sensitive, Mask: mask, CreatedAt: store.Now(), Availability: "available", Size: strconv.Itoa(len(b))}
	limits, e := s.limits(ctx, workspace)
	if e != nil {
		return item, e
	}
	retention := time.Duration(limits.RedactedDays) * 24 * time.Hour
	if sensitive {
		retention = time.Duration(limits.RawDays) * 24 * time.Hour
	}
	item.ExpiresAt = time.Now().Add(retention).UTC().Format(time.RFC3339Nano)
	var err error
	if sensitive {
		k, e := s.Privacy.WorkspaceKey(workspace)
		if e != nil {
			return item, e
		}
		b, err = privacy.Encrypt(k, b, []byte(workspace+":"+kind))
		if err != nil {
			return item, err
		}
	} else {
		if kind != "screenshot" && capture == nil && !flow {
			b = pc.Redact(b)
		}
	}
	item.ModelAllowed = mask == "masked" && !sensitive && kind == "network_flow" && pc.ModelTextAllowed()
	proof := policyProof{EvidenceID: item.EvidenceID, WorkspaceID: workspace, Fingerprint: pc.Fingerprint(), Kind: kind, Source: "workspace-text", PageAllowed: item.ModelAllowed}
	if flow {
		proof.Source = "flow"
	}
	if capture != nil {
		item.AppContext = capture.AppContext()
		item.CaptureSeq = capture.CaptureSeq()
		item.ModelAllowed = capture.ModelAllowed() && !sensitive
		proof.Source = "capture"
		proof.Platform = capture.Platform()
		proof.AppContext = item.AppContext
		proof.CaptureSeq = item.CaptureSeq
		proof.PageAllowed = item.ModelAllowed
	}
	item.Size = strconv.Itoa(len(b))
	item.Hash = privacy.Hash(b)
	if err = s.makeRoom(ctx, workspace, int64(len(b)), time.Now(), true); err != nil {
		return item, err
	}

	dir := filepath.Join(s.DB.Root, "objects", item.Hash[:2])
	if err = os.MkdirAll(dir, 0700); err != nil {
		return item, err
	}
	path := filepath.Join(dir, item.Hash)
	tmp, err := os.CreateTemp(dir, ".object-")
	if err != nil {
		return item, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	ce := tmp.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return item, err
	}
	created := false
	if err = os.Link(tmpName, path); err == nil {
		created = true
	} else if !os.IsExist(err) {
		return item, err
	} else {
		existing, readErr := os.ReadFile(path)
		if readErr != nil || privacy.Hash(existing) != item.Hash {
			return item, errors.New("OBJECT_IDENTITY_COLLISION")
		}
	}
	published := false
	defer func() {
		if published || !created {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var count int
		if s.DB.DB.QueryRowContext(cleanup, "SELECT COUNT(*) FROM docs WHERE kind='evidence' AND json_extract(body,'$.hash')=?", item.Hash).Scan(&count) == nil && count == 0 {
			_ = os.Remove(path)
		}
	}()
	df, e := os.Open(dir)
	if e != nil {
		return item, e
	}
	err = df.Sync()
	df.Close()
	if err != nil {
		return item, err
	}
	proof.Hash = item.Hash
	// Re-read secret values as well as the workspace revision before commit. The
	// revision guard and both records are committed in one SQLite transaction.
	current, currentRevision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return item, err
	}
	if currentRevision != revision || current.Fingerprint() != pc.Fingerprint() {
		return item, errors.New("CAPTURE_PRIVACY_POLICY_CHANGED")
	}
	err = s.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "evidence", ID: item.EvidenceID, Workspace: workspace, Value: item, CreateOnly: true}, {Kind: "evidence_policy", ID: item.EvidenceID, Workspace: workspace, Value: proof, CreateOnly: true}}, "evidence.updated", item.EvidenceID, nil)
	published = err == nil
	return item, err
}
func (s *Store) Read(ctx context.Context, id, workspace, actor string, raw bool) ([]byte, contracts.EvidenceItem, error) {
	pc, _, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, contracts.EvidenceItem{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read(ctx, id, workspace, actor, raw, pc, false)
}
func (s *Store) read(ctx context.Context, id, workspace, actor string, raw bool, pc *privacy.Context, model bool) ([]byte, contracts.EvidenceItem, error) {
	var i contracts.EvidenceItem
	_, err := s.DB.Get(ctx, "evidence", id, &i)
	if err != nil {
		return nil, i, err
	}
	if i.WorkspaceID != workspace {
		return nil, i, errors.New("FORBIDDEN")
	}
	if i.Sensitive && !raw {
		return nil, i, errors.New("RAW_SCOPE_REQUIRED")
	}
	if !raw && (model || i.Kind == "screenshot") {
		if err = s.checkPolicy(ctx, i, pc, model); err != nil {
			return nil, i, err
		}
	}
	if i.Availability != "available" {
		return nil, i, errors.New("ARTIFACT_" + strings.ToUpper(i.Availability))
	}
	if len(i.Hash) != 64 {
		return nil, i, errors.New("corrupt object identity")
	}
	b, err := os.ReadFile(filepath.Join(s.DB.Root, "objects", i.Hash[:2], i.Hash))
	if err != nil {
		return nil, i, err
	}
	if privacy.Hash(b) != i.Hash {
		return nil, i, errors.New("OBJECT_HASH_MISMATCH")
	}
	if i.Encrypted {
		k, e := s.Privacy.WorkspaceKey(workspace)
		if e != nil {
			return nil, i, e
		}
		b, err = privacy.Decrypt(k, b, []byte(workspace+":"+i.Kind))
		if err != nil {
			return nil, i, err
		}
	}
	if raw {
		if err = s.DB.Append(ctx, workspace, "evidence.raw_read", id, map[string]any{"actor": actor}); err != nil {
			return nil, i, err
		}
	}
	current, _, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, i, err
	}
	if !raw && (model || i.Kind == "screenshot") {
		if err = s.checkPolicy(ctx, i, current, model); err != nil {
			return nil, i, err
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
	return b, i, nil
}
func (s *Store) Lease(id string) func() {
	s.mu.Lock()
	s.refs[id]++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.refs[id]--
		if s.refs[id] <= 0 {
			delete(s.refs, id)
		}
		s.mu.Unlock()
	}
}
func (s *Store) Collect(ctx context.Context, workspace string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.makeRoom(ctx, workspace, 0, now, false)
}

func (s *Store) Export(ctx context.Context, workspace, runID, actor, profile string, report any, rawPlanID string) (string, error) {
	if profile != "share" && profile != "full" {
		return "", errors.New("invalid export profile")
	}
	pc, e := s.PrivacyContext(ctx, workspace)
	if e != nil {
		return "", e
	}
	b, e := s.exportReport(report, pc)
	if e != nil {
		return "", e
	}
	var generic any
	if e = json.Unmarshal(b, &generic); e != nil {
		return "", e
	}
	refs := map[string]bool{}
	findRefs(generic, refs)
	rawObjects := map[string]bool{}
	var rawPlan RawExportPlan
	if profile == "full" {
		if rawPlanID == "" {
			return "", errors.New("RAW_EXPORT_CONFIRMATION_REQUIRED")
		}
		rawPlan, e = s.claimRawExport(ctx, workspace, runID, actor, rawPlanID, pc.Fingerprint(), refs)
		if e != nil {
			return "", e
		}
		for _, id := range rawExportIDs(rawPlan) {
			rawObjects[id] = true
		}
	} else if rawPlanID != "" {
		return "", errors.New("RAW_EXPORT_PLAN_REQUIRES_FULL_PROFILE")
	}

	dir := filepath.Join(s.DB.Root, "exports")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	file, e := os.CreateTemp(dir, "vilox-report-*.zip")
	if e != nil {
		return "", e
	}
	path := file.Name()
	success := false
	defer func() {
		file.Close()
		if !success {
			os.Remove(path)
		}
	}()
	if e = file.Chmod(0600); e != nil {
		return "", e
	}
	z := zip.NewWriter(file)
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
		return "", e
	}
	rows, e := s.DB.List(ctx, "evidence", workspace)
	if e != nil {
		return "", e
	}
	releases := []func(){}
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for _, r := range rows {
		var item contracts.EvidenceItem
		if e = json.Unmarshal(r, &item); e != nil {
			return "", e
		}
		if !refs[item.EvidenceID] || item.Availability != "available" || item.Sensitive && !rawObjects[item.EvidenceID] {
			continue
		}
		if item.Mask == "mask_unreliable" && !rawObjects[item.EvidenceID] {
			continue
		}
		release := s.Lease(item.EvidenceID)
		releases = append(releases, release)
		data, _, err := s.Read(ctx, item.EvidenceID, workspace, actor, item.Sensitive)
		if err != nil {
			return "", err
		}
		if item.Kind != "screenshot" && !rawObjects[item.EvidenceID] {
			current, e := s.PrivacyContext(ctx, workspace)
			if e != nil {
				return "", e
			}
			data = s.redactReadData(ctx, item, data, current)
		}
		if e = write("evidence/"+item.EvidenceID, data); e != nil {
			return "", e
		}
	}
	viewer := `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'"><title>Vilox report</title><style>body{font:14px system-ui;margin:24px;max-width:1100px}pre{white-space:pre-wrap;overflow-wrap:anywhere}h1{font-size:24px}.note{color:#8f5600}</style><h1>Vilox · 离线报告</h1><p class="note">封存版本，只读。已处理已知秘密；不保证清除未知个人信息。证据到期或未包含时不能重核完整证据。</p><pre id="report"></pre><script>document.getElementById('report').textContent=JSON.stringify(JSON.parse(new TextDecoder().decode(Uint8Array.from(atob('` + base64.StdEncoding.EncodeToString(b) + `'),c=>c.charCodeAt(0)))),null,2)</script>`
	if e = write("index.html", []byte(viewer)); e != nil {
		return "", e
	}
	manifest, _ := json.MarshalIndent(map[string]any{"runId": runID, "profile": profile, "sealedAt": store.Now(), "objects": entries, "rawExportPlanId": rawPlan.PlanID, "rawEvidenceIds": rawExportIDs(rawPlan), "notice": "Known policy objects processed; explicitly confirmed raw objects contain original sensitive data."}, "", "  ")
	if e = write("manifest.json", manifest); e != nil {
		return "", e
	}
	if e = z.Close(); e != nil {
		return "", e
	}
	if e = file.Sync(); e != nil {
		return "", e
	}
	current, revision, e := s.preparePrivacy(ctx, workspace)
	if e != nil {
		return "", e
	}
	if current.Fingerprint() != pc.Fingerprint() {
		return "", errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	if e = s.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "audit", ID: store.ID("audit"), Workspace: workspace, Value: map[string]any{"event": "report.export", "subject": runID, "at": store.Now(), "data": map[string]any{"actor": actor, "profile": profile, "archiveHash": hashFile(path), "rawExportPlanId": rawPlan.PlanID, "rawEvidenceIds": rawExportIDs(rawPlan)}}}}, "report.export", runID, map[string]any{"actor": actor, "profile": profile}); e != nil {
		return "", e
	}
	success = true
	return path, nil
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
func hashFile(path string) string {
	b, e := os.ReadFile(path)
	if e != nil {
		return ""
	}
	return privacy.Hash(b)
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
	if e = json.Unmarshal(raw, &original); e != nil {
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
		if e = json.Unmarshal(payload, &value); e != nil {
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
