package store

// This maintenance path never calls Open: planning must not install projections,
// run recovery, or start an evidence publisher. The caller holds all host locks.
import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

const OfflineResetScope = "discard-local-execution-history-and-device-registration-preserve-authored-assets-v1"

type OfflineDocument struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}
type OfflineFile struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	ModifiedNS int64  `json:"modifiedNs"`
	Mode       string `json:"mode"`
}
type OfflineProducer struct {
	Owner string `json:"owner"`
	PID   int    `json:"pid"`
	Group bool   `json:"processGroup"`
}
type OfflineCleanupPlan struct {
	Scope                  string            `json:"scope"`
	StateRoot              string            `json:"stateRoot"`
	StoreID                string            `json:"storeId"`
	Fingerprint            string            `json:"fingerprint"`
	Keep                   []OfflineDocument `json:"keep"`
	Delete                 []OfflineDocument `json:"delete"`
	DeleteCounts           map[string]int    `json:"deleteCounts"`
	DiscardedUnresolved    []OfflineDocument `json:"discardedUnresolved"`
	EvidenceObjectsKept    int               `json:"evidenceObjectsKept"`
	EvidenceObjectsDeleted int               `json:"evidenceObjectsDeleted"`
	EvidenceHashesKept     []string          `json:"evidenceHashesKept"`
	TablesCleared          map[string]int64  `json:"tablesCleared"`
	FilesKept              []OfflineFile     `json:"filesKept"`
	FilesDeleted           []OfflineFile     `json:"filesDeleted"`
	DirectoriesDeleted     []OfflineFile     `json:"directoriesDeleted"`
	LiveProducers          []OfflineProducer `json:"liveProducers"`
	Blockers               []string          `json:"blockers"`
}

var offlineAssetKinds = offlineWords("case_draft case_version definition exploration_definition mock_set network_rule_revision coverage_head coverage_revision baseline model_settings workspace store_identity network_ca")

// Unknown kinds are shown in the plan and block apply, rather than accidentally
// treating a newly introduced user configuration as disposable runtime state.
var offlineHistoryKinds = offlineWords(`ai_selector_proposal android_attempt_capture android_capture android_capture_event android_capture_owner android_capture_request android_vpn_capture app app_execution_receipt app_operation app_recovery_action app_recovery_plan app_release_decision app_retirement app_sdk_reconciliation app_sdk_result app_sdk_session app_source assignment_state attempt attempt_operations attempt_source_retirement audit binding capture_executor_retirement closure connection debug_checkpoint device device_execution device_stream discovery_candidate evidence evidence_capture executor_replacement executor_replacement_owner exploration failure_triage flow goal goal_decision harmony_attempt_capture harmony_capture harmony_capture_event harmony_capture_owner harmony_vpn_capture hold host_route_attempt host_route_capture host_route_handover host_route_relay host_route_relay_attachment host_route_relay_lease host_route_run host_service_route input input_act_evidence input_reconciliation ios_capture_preparation ios_packet_attempt_capture ios_packet_capture ios_packet_capture_event ios_packet_capture_owner ios_packet_configuration_lease ios_physical_proxy_lease ios_proxy_configuration ios_proxy_configuration_active ios_proxy_configuration_phase ios_simulator_capture ios_simulator_capture_event ios_simulator_capture_owner ios_simulator_source_cursor host_capture host_capture_event host_capture_checkpoint_operation host_capture_owner host_capture_source_cursor host_capture_registry host_capture_lease lifecycle_source kernel_boot_retirement manual_network_snapshot native_lifecycle_source native_operation native_session network_attempt_rule_head network_attempt_rule_snapshot network_binding_source network_flow_source network_capture_carrier network_decode network_decode_stream network_decode_stream_init network_decode_stream_output network_decoder_context network_endpoint network_exchange network_mock_state network_mock_generation webview_input_receipt network_mock_allocation network_native_preapplication_gap network_recording network_recording_archive network_replay_archive network_rule_application network_session network_stream_chunk network_tcp_host_retirement network_tls_preapplication_gap network_transport_bytes network_transport_chunk network_transport_retirement observation preparation principal proxy_attachment proxy_attachment_owner proxy_route recording_hold recording_operation recording_session report report_archive run run_app_receipt run_device_snapshot run_native_scope run_plan run_rejection verification_request view_lease visual_target web_native_anchor webview_capture worker_context worker_process`)

var offlineProducerKinds = offlineWords("app_source native_operation closure worker_process worker_context app_operation app_retirement native_lifecycle_source lifecycle_source ios_capture_preparation")
var offlineTemporaryPrincipalKinds = offlineWords("worker cli desktop mcp mcp-device program")

func offlineWords(s string) map[string]bool {
	m := map[string]bool{}
	for _, word := range strings.Fields(s) {
		m[word] = true
	}
	return m
}
func offlineHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func offlineDB(root string, writable bool) (*sql.DB, error) {
	mode, pragmas := "ro", []string{"query_only(ON)", "foreign_keys(ON)"}
	if writable {
		mode, pragmas = "rw", []string{"foreign_keys(ON)", "synchronous(FULL)", "fullfsync(ON)"}
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(root, "state.sqlite"), url.Values{"mode": {mode}, "_pragma": pragmas}))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var format string
	if err = db.QueryRow("SELECT format FROM state_format WHERE id=1").Scan(&format); err != nil || format != StateFormat {
		db.Close()
		return nil, ErrUnsupportedStateFormat
	}
	return db, nil
}

// OfflineCleanupInventory does not mutate the database or dispatch any effect.
// All body bytes are hashed in memory; receipts contain no model keys/tokens.
func OfflineCleanupInventory(ctx context.Context, root string, probeIdentity func(map[string]any) (bool, error)) (plan OfflineCleanupPlan, result error) {
	db, err := offlineDB(root, false)
	if err != nil {
		return plan, err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return plan, err
	}
	defer tx.Rollback()
	plan = OfflineCleanupPlan{Scope: OfflineResetScope, StateRoot: root, DeleteCounts: map[string]int{}, TablesCleared: map[string]int64{}, Blockers: []string{}, LiveProducers: []OfflineProducer{}}
	documents := map[string]OfflineDocument{}
	evidenceBodies := map[string][]byte{}
	keep := map[string]bool{}
	refs := map[string]bool{}
	rows, err := tx.QueryContext(ctx, "SELECT kind,id,body,revision,workspace,created FROM docs ORDER BY kind,id")
	if err != nil {
		return plan, err
	}
	fingerprint := sha256.New()
	for rows.Next() {
		var kind, id, workspace, created string
		var raw []byte
		var rev int64
		if err = rows.Scan(&kind, &id, &raw, &rev, &workspace, &created); err != nil {
			rows.Close()
			return plan, err
		}
		key := kind + ":" + id
		bodyHash := offlineHash(raw)
		fmt.Fprintf(fingerprint, "%q %q %q %d %q %s\n", kind, id, workspace, rev, created, bodyHash)
		var body any
		var decodeError error
		if offlineAssetKinds[kind] || kind == "principal" || offlineProducerKinds[kind] || !offlineHistoryKinds[kind] {
			decodeError = json.Unmarshal(raw, &body)
		}
		if decodeError != nil && (offlineAssetKinds[kind] || kind == "principal" || !offlineHistoryKinds[kind]) {
			rows.Close()
			return plan, fmt.Errorf("invalid retained/unclassified JSON at %s", key)
		}
		documents[key] = OfflineDocument{kind, id, bodyHash}
		if kind == "evidence" {
			evidenceBodies[key] = raw
		}
		retained := offlineAssetKinds[kind]
		if kind == "principal" {
			m, ok := body.(map[string]any)
			if !ok {
				rows.Close()
				return plan, fmt.Errorf("invalid principal %s", id)
			}
			role, _ := m["kind"].(string)
			retained = role == "operator" || role == "mcp-bootstrap"
			if !retained && !offlineTemporaryPrincipalKinds[role] {
				plan.Blockers = append(plan.Blockers, "unclassified principal kind at "+id)
			}
		}
		if !retained && !offlineHistoryKinds[kind] {
			plan.Blockers = append(plan.Blockers, "unclassified document kind "+kind)
		}
		if retained {
			keep[key] = true
			offlineStrings(body, func(s string) { refs[s] = true })
			if kind == "store_identity" && id == "active" {
				m, _ := body.(map[string]any)
				plan.StoreID, _ = m["id"].(string)
			}
		}
		if !retained {
			m, _ := body.(map[string]any)
			if offlineProducerKinds[kind] && (kind != "closure" || m["status"] != "closed" && m["status"] != "superseded") {
				offlineCheckProducers(body, key, &plan, probeIdentity)
			}
			var input struct {
				Settlement string `json:"settlement"`
			}
			if kind == "input" {
				_ = json.Unmarshal(raw, &input)
			}
			unresolved := kind == "input" && (input.Settlement == "unknown" || input.Settlement == "running") || kind == "closure" && m["status"] != "closed" && m["status"] != "superseded"
			if unresolved {
				plan.DiscardedUnresolved = append(plan.DiscardedUnresolved, OfflineDocument{kind, id, bodyHash})
			}
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return plan, err
	}
	remoteBlockers, err := offlineRemoteResourceBlockers(ctx, tx)
	if err != nil {
		return plan, err
	}
	plan.Blockers = append(plan.Blockers, remoteBlockers...)
	if plan.StoreID == "" {
		return plan, errors.New("STORE_IDENTITY_MISSING")
	}
	// Frozen snapshots are also authoritative asset roots, including older
	// accepted baselines that differ from the workspace's current baseline.
	definitionRoot := filepath.Join(root, "definitions")
	if err = offlineWalk(definitionRoot, func(path string, info os.FileInfo) error {
		if info.IsDir() {
			return nil
		}
		file, e := OfflineFileSnapshot(path)
		if e != nil {
			return e
		}
		plan.FilesKept = append(plan.FilesKept, file)
		if filepath.Base(path) == "snapshot.json" {
			var value any
			raw, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			if e = json.Unmarshal(raw, &value); e != nil {
				return e
			}
			offlineStrings(value, func(s string) { refs[s] = true })
		}
		return nil
	}); err != nil {
		return plan, err
	}
	// Follow only evidence references from retained assets. Evidence metadata's
	// provenance IDs do not retain an entire historical Run/observation graph.
	for key, raw := range evidenceBodies {
		if !strings.HasPrefix(key, "evidence:") {
			continue
		}
		id := strings.TrimPrefix(key, "evidence:")
		if refs[id] {
			keep[key] = true
			var v any
			_ = json.Unmarshal(raw, &v)
			m, _ := v.(map[string]any)
			if h, ok := m["hash"].(string); ok {
				refs[h] = true
			}
		}
	}
	keys := make([]string, 0, len(documents))
	for key := range documents {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := documents[key]
		kind := d.Kind
		if keep[key] {
			plan.Keep = append(plan.Keep, d)
		} else {
			plan.Delete = append(plan.Delete, d)
			plan.DeleteCounts[kind]++
		}
	}
	for ref := range refs {
		if strings.HasPrefix(ref, "ev_") {
			if _, ok := documents["evidence:"+ref]; !ok {
				plan.Blockers = append(plan.Blockers, "retained asset evidence missing "+ref)
			}
		}
	}
	for _, table := range []string{"events", "requests", "input_generation"} {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(newCount(&plan, table)); err != nil {
			return plan, err
		}
	}
	// Hash all auxiliary rows too: plan/apply rejects changed request/projection
	// state even when canonical document bodies happen to be unchanged.
	tables, err := tx.QueryContext(ctx, "SELECT name,sql FROM sqlite_master WHERE type='table' ORDER BY name")
	if err != nil {
		return plan, err
	}
	names := []string{}
	for tables.Next() {
		var name string
		var schema sql.NullString
		if err = tables.Scan(&name, &schema); err != nil {
			tables.Close()
			return plan, err
		}
		fmt.Fprintf(fingerprint, "table %q %q\n", name, schema.String)
		names = append(names, name)
	}
	if err = errors.Join(tables.Err(), tables.Close()); err != nil {
		return plan, err
	}
	knownTables := offlineWords("state_format docs events requests evidence_objects evidence_index evidence_object_refs evidence_workspace_objects evidence_workspace_usage evidence_reference_revision input_generation network_index studio_collection_revision sqlite_sequence")
	for _, table := range names {
		if !knownTables[table] {
			plan.Blockers = append(plan.Blockers, "unclassified table "+table)
			continue
		}
		if table == "docs" {
			continue
		}
		if err = offlineFingerprintTable(ctx, tx, table, fingerprint); err != nil {
			return plan, err
		}
	}
	rows, err = tx.QueryContext(ctx, "SELECT hash,size FROM evidence_objects ORDER BY hash")
	if err != nil {
		return plan, err
	}
	for rows.Next() {
		var hash string
		var size int64
		if err = rows.Scan(&hash, &size); err != nil {
			rows.Close()
			return plan, err
		}
		if refs[hash] {
			plan.EvidenceHashesKept = append(plan.EvidenceHashesKept, hash)
			plan.EvidenceObjectsKept++
		} else {
			plan.EvidenceObjectsDeleted++
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return plan, err
	}
	deleteDirs := offlineWords("jobs attempt-workers comparisons exports report-archives app-sources app-artifacts app-sdk-receipts preparation ios-simulator-capture .DS_Store")
	preserveEntries := offlineWords("state.sqlite state.sqlite-wal state.sqlite-shm host.lock definitions install-assets plugins")
	entries, err := os.ReadDir(root)
	if err != nil {
		return plan, err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(root, name)
		if preserveEntries[name] && name != "install-assets" {
			continue
		}
		if !deleteDirs[name] && name != "install-assets" {
			plan.Blockers = append(plan.Blockers, "unclassified state-root entry "+name)
			continue
		}
		if err = offlineWalk(path, func(path string, info os.FileInfo) error {
			if info.IsDir() {
				if deleteDirs[name] {
					plan.DirectoriesDeleted = append(plan.DirectoriesDeleted, offlineFileMetadata(path, info))
				}
				return nil
			}
			file := offlineFileMetadata(path, info)
			base := filepath.Base(path)
			assetHash := strings.Split(base, ".")[0]
			if name == "install-assets" && (refs[path] || refs[assetHash]) {
				var e error
				file, e = OfflineFileSnapshot(path)
				if e != nil {
					return e
				}
				plan.FilesKept = append(plan.FilesKept, file)
			} else {
				plan.FilesDeleted = append(plan.FilesDeleted, file)
				if strings.HasSuffix(path, ".json") && (name == "app-sources" || name == "ios-simulator-capture") {
					raw, e := os.ReadFile(path)
					if e != nil {
						return e
					}
					var v any
					if json.Unmarshal(raw, &v) == nil {
						offlineCheckProducers(v, path, &plan, probeIdentity)
					}
				}
			}
			return nil
		}); err != nil {
			return plan, err
		}
	}
	if err = offlineVerifyProjections(ctx, tx); err != nil {
		plan.Blockers = append(plan.Blockers, err.Error())
	}
	sort.Strings(plan.Blockers)
	sort.Slice(plan.LiveProducers, func(i, j int) bool {
		a, b := plan.LiveProducers[i], plan.LiveProducers[j]
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		return !a.Group && b.Group
	})
	plan.Fingerprint = hex.EncodeToString(fingerprint.Sum(nil))
	return plan, tx.Commit()
}

// Count scans cannot take a pointer into a map. The temporary custom scanner
// updates the exact entry without exposing any document body.
type offlineCount struct {
	plan  *OfflineCleanupPlan
	table string
}

func newCount(p *OfflineCleanupPlan, t string) *offlineCount { return &offlineCount{p, t} }
func (c *offlineCount) Scan(value any) error {
	n, ok := value.(int64)
	if !ok {
		return errors.New("invalid count")
	}
	c.plan.TablesCleared[c.table] = n
	return nil
}

func offlineStrings(v any, visit func(string)) {
	switch x := v.(type) {
	case string:
		visit(x)
	case []any:
		for _, v := range x {
			offlineStrings(v, visit)
		}
	case map[string]any:
		for _, v := range x {
			offlineStrings(v, visit)
		}
	}
}

// Local process exit cannot retire an Agent's remote capture or executor.
// Their canonical closures remain the owner until formal close or an explicit
// executor reset proves retirement. Historical unknown operations are separate.
func offlineRemoteResourceBlockers(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,body FROM docs WHERE kind='closure' ORDER BY id")
	if err != nil {
		return nil, err
	}
	var pending []contracts.ResourceClosure
	for rows.Next() {
		var id string
		var raw []byte
		if err = rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		var resource contracts.ResourceClosure
		if json.Unmarshal(raw, &resource) != nil {
			rows.Close()
			return nil, fmt.Errorf("invalid resource closure at %s", id)
		}
		switch resource.Kind {
		case "android_vpn_capture", "harmony_vpn_capture", "ios_packet_vpn_capture", "ios_packet_configuration_lease", "ios_proxy_configuration", "android_native_process", "harmony_native_process", "harmony_uitest_process", "harmony_editor_jobs", "ios_physical_process":
			if resource.Status != "closed" || resource.ProofRef == "" {
				pending = append(pending, resource)
			}
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var blockers []string
	for _, resource := range pending {
		if (resource.Kind == "android_native_process" || resource.Kind == "harmony_native_process" || resource.Kind == "harmony_uitest_process" || resource.Kind == "harmony_editor_jobs" || resource.Kind == "ios_physical_process") && resource.Status != "closed" {
			var raw []byte
			err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind='preparation' AND id=?", resource.OwnerID).Scan(&raw)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err == nil {
				var preparation struct {
					Steps []contracts.PreparationStep `json:"steps"`
				}
				if json.Unmarshal(raw, &preparation) != nil {
					return nil, fmt.Errorf("invalid preparation steps at %s", resource.OwnerID)
				}
				linked, undispatched := false, true
				for _, step := range preparation.Steps {
					for _, id := range step.ResourceIDs {
						if id == resource.ResourceID {
							linked = true
							undispatched = undispatched && step.State == "planned"
							break
						}
					}
				}
				if linked && undispatched {
					continue
				}
			}
		}
		blockers = append(blockers, fmt.Sprintf("remote resource unretired: kind=%s resource=%s owner=%s device=%s; formally close the capture/preparation or explicitly retire/reset the executor before offline history cleanup", resource.Kind, resource.ResourceID, resource.OwnerID, resource.DeviceID))
	}
	return blockers, nil
}

func offlineCheckProducers(v any, owner string, p *OfflineCleanupPlan, probeIdentity func(map[string]any) (bool, error)) {
	switch x := v.(type) {
	case []any:
		for _, v := range x {
			offlineCheckProducers(v, owner, p, probeIdentity)
		}
	case map[string]any:
		if _, ok := x["Executable"].(string); ok {
			alive, err := probeIdentity(x)
			if alive || err != nil {
				n, _ := x["PID"].(float64)
				p.LiveProducers = append(p.LiveProducers, OfflineProducer{owner, int(n), false})
				p.Blockers = append(p.Blockers, fmt.Sprintf("local producer identity alive or unconfirmed: owner=%s pid=%d", owner, int(n)))
			}
		}
		// A historical PGID has no process birth/executable identity and may
		// now belong to an unrelated system group. Only actual host identities
		// are admissible here; the parent records its current producer inventory.
		for _, value := range x {
			offlineCheckProducers(value, owner, p, probeIdentity)
		}
	}
}

func offlineFileMetadata(path string, info os.FileInfo) OfflineFile {
	return OfflineFile{Path: path, Size: info.Size(), ModifiedNS: info.ModTime().UnixNano(), Mode: info.Mode().String()}
}

// OfflineFileSnapshot hashes package bytes as a stream, never a whole-buffer copy.
func OfflineFileSnapshot(path string) (OfflineFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return OfflineFile{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return OfflineFile{}, err
	}
	if !info.Mode().IsRegular() {
		return OfflineFile{}, fmt.Errorf("not a regular file: %s", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return OfflineFile{}, err
	}
	record := offlineFileMetadata(path, info)
	record.SHA256 = hex.EncodeToString(h.Sum(nil))
	record.Size = n
	return record, nil
}

func offlineWalk(root string, visit func(string, os.FileInfo) error) error {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("maintenance refuses symlink %s", path)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("maintenance refuses special file %s", path)
		}
		return visit(path, info)
	})
}
func offlineFingerprintTable(ctx context.Context, tx *sql.Tx, table string, h io.Writer) error {
	rows, err := tx.QueryContext(ctx, "SELECT * FROM "+table+" ORDER BY rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range ptrs {
			ptrs[i] = &values[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				values[i] = offlineHash(b)
			}
		}
		raw, err := json.Marshal(values)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %s\n", table, raw)
	}
	return rows.Err()
}

func offlineVerifyProjections(ctx context.Context, tx *sql.Tx) error {
	checks := []string{
		`SELECT count(*) FROM evidence_index i LEFT JOIN docs d ON d.kind='evidence' AND d.id=i.id WHERE d.id IS NULL OR d.workspace!=i.workspace OR json_extract(d.body,'$.hash')!=i.hash`,
		`SELECT count(*) FROM docs d LEFT JOIN evidence_index i ON i.id=d.id WHERE d.kind='evidence' AND i.id IS NULL`,
		`SELECT count(*) FROM (SELECT hash,size,count(*) refs FROM evidence_index GROUP BY hash,size EXCEPT SELECT hash,size,refs FROM evidence_object_refs)`,
		`SELECT count(*) FROM (SELECT hash,size,refs FROM evidence_object_refs EXCEPT SELECT hash,size,count(*) FROM evidence_index GROUP BY hash,size)`,
		`SELECT count(*) FROM (SELECT workspace,hash,size,count(*) FROM evidence_index GROUP BY workspace,hash,size EXCEPT SELECT workspace,hash,size,refs FROM evidence_workspace_objects)`,
		`SELECT count(*) FROM (SELECT workspace,hash,size,refs FROM evidence_workspace_objects EXCEPT SELECT workspace,hash,size,count(*) FROM evidence_index GROUP BY workspace,hash,size)`,
		`SELECT count(*) FROM evidence_workspace_usage u WHERE u.bytes!=coalesce((SELECT sum(size) FROM evidence_workspace_objects o WHERE o.workspace=u.workspace),0)`,
		`SELECT count(*) FROM evidence_workspace_objects o WHERE NOT EXISTS(SELECT 1 FROM evidence_workspace_usage u WHERE u.workspace=o.workspace)`,
		`SELECT count(*) FROM network_index i LEFT JOIN docs d ON d.kind=i.kind AND d.id=i.id WHERE d.id IS NULL OR i.workspace!=d.workspace`,
		`SELECT count(*) FROM docs d WHERE kind IN ('flow','manual_network_snapshot','network_stream_chunk') AND NOT EXISTS(SELECT 1 FROM network_index i WHERE i.kind=d.kind AND i.id=d.id)`,
	}
	for i, q := range checks {
		var count int
		if err := tx.QueryRowContext(ctx, q).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("OFFLINE_PROJECTION_INCONSISTENT_%d", i)
		}
	}
	return nil
}

// ApplyOfflineCleanup requires its locked caller to recompute/compare the plan, then deletes
// through canonical docs (and their existing triggers), then verifies projections.
// Unknown effects remain unknown: removal is user-requested local data discard.
func ApplyOfflineCleanup(ctx context.Context, expected OfflineCleanupPlan, probeIdentity func(map[string]any) (bool, error)) error {
	return applyOfflineCleanup(ctx, expected, probeIdentity, false)
}

// ApplyOfflineCleanupDiscardingBlockers is the explicit user-authorized history
// reset for a reviewed plan whose old external effects cannot be proven closed.
// Every planned document and file is still hash/metadata checked. Blockers are
// discarded with the history and remain unknown; this function does not turn
// them into successful closures or make their old identities reusable.
func ApplyOfflineCleanupDiscardingBlockers(ctx context.Context, expected OfflineCleanupPlan, probeIdentity func(map[string]any) (bool, error)) error {
	return applyOfflineCleanup(ctx, expected, probeIdentity, true)
}

func applyOfflineCleanup(ctx context.Context, expected OfflineCleanupPlan, probeIdentity func(map[string]any) (bool, error), discardBlockers bool) error {
	current := expected
	if current.Scope != OfflineResetScope {
		return errors.New("OFFLINE_SCOPE_INVALID")
	}
	if !discardBlockers && len(current.Blockers) > 0 {
		return errors.New("OFFLINE_PLAN_BLOCKED")
	}
	db, err := offlineDB(current.StateRoot, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !discardBlockers {
		remoteBlockers, err := offlineRemoteResourceBlockers(ctx, tx)
		if err != nil {
			return err
		}
		if len(remoteBlockers) > 0 {
			return errors.New("OFFLINE_PLAN_BLOCKED")
		}
	}
	if discardBlockers {
		var documentCount int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&documentCount); err != nil {
			return err
		}
		if documentCount != len(current.Keep)+len(current.Delete) {
			return errors.New("OFFLINE_DOCUMENT_COUNT_CHANGED")
		}
		if _, err = tx.ExecContext(ctx, "CREATE TEMP TABLE maintenance_planned_docs(kind TEXT NOT NULL,id TEXT NOT NULL,body_sha256 TEXT NOT NULL,kept INTEGER NOT NULL,PRIMARY KEY(kind,id))"); err != nil {
			return err
		}
		statement, err := tx.PrepareContext(ctx, "INSERT INTO maintenance_planned_docs(kind,id,body_sha256,kept) VALUES(?,?,?,?)")
		if err != nil {
			return err
		}
		for _, d := range current.Keep {
			if _, err = statement.ExecContext(ctx, d.Kind, d.ID, d.SHA256, true); err != nil {
				_ = statement.Close()
				return err
			}
		}
		for _, d := range current.Delete {
			if _, err = statement.ExecContext(ctx, d.Kind, d.ID, d.SHA256, false); err != nil {
				_ = statement.Close()
				return err
			}
		}
		if err = statement.Close(); err != nil {
			return err
		}
		var uncovered int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM docs d LEFT JOIN maintenance_planned_docs p ON p.kind=d.kind AND p.id=d.id WHERE p.kind IS NULL").Scan(&uncovered); err != nil {
			return err
		}
		if uncovered != 0 {
			return errors.New("OFFLINE_DOCUMENT_IDENTITIES_CHANGED")
		}
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM maintenance_planned_docs p LEFT JOIN docs d ON d.kind=p.kind AND d.id=p.id WHERE d.kind IS NULL").Scan(&uncovered); err != nil {
			return err
		}
		if uncovered != 0 {
			return errors.New("OFFLINE_DOCUMENT_IDENTITIES_CHANGED")
		}
		for _, d := range current.Delete {
			var raw []byte
			if err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&raw); err != nil {
				return err
			}
			if offlineHash(raw) != d.SHA256 {
				return errors.New("OFFLINE_DOCUMENT_CHANGED")
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM docs WHERE kind=? AND id=?", d.Kind, d.ID); err != nil {
				return err
			}
		}
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&documentCount); err != nil {
			return err
		}
		if documentCount != len(current.Keep) {
			return errors.New("OFFLINE_DOCUMENT_DELETE_INCOMPLETE")
		}
	} else {
		for _, d := range current.Delete {
			var raw []byte
			if err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&raw); err != nil {
				return err
			}
			if offlineHash(raw) != d.SHA256 {
				return errors.New("OFFLINE_DOCUMENT_CHANGED")
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM docs WHERE kind=? AND id=?", d.Kind, d.ID); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"events", "requests", "input_generation"} {
		if _, err = tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "CREATE TEMP TABLE maintenance_keep_objects(hash TEXT PRIMARY KEY)"); err != nil {
		return err
	}
	for _, hash := range current.EvidenceHashesKept {
		if _, err = tx.ExecContext(ctx, "INSERT INTO maintenance_keep_objects VALUES(?)", hash); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM evidence_objects WHERE NOT EXISTS(SELECT 1 FROM evidence_index WHERE evidence_index.hash=evidence_objects.hash) AND NOT EXISTS(SELECT 1 FROM maintenance_keep_objects k WHERE k.hash=evidence_objects.hash)"); err != nil {
		return err
	}
	if err = offlineVerifyProjections(ctx, tx); err != nil {
		return err
	}
	for _, d := range current.Keep {
		var raw []byte
		if err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&raw); err != nil {
			return err
		}
		if offlineHash(raw) != d.SHA256 {
			return errors.New("OFFLINE_ASSET_CHANGED")
		}
		if d.Kind == "evidence" {
			var hash string
			var size int64
			if err = tx.QueryRowContext(ctx, "SELECT hash,size FROM evidence_index WHERE id=?", d.ID).Scan(&hash, &size); err != nil {
				return err
			}
			if err = verifyEvidenceObject(ctx, tx, hash, size, nil); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// DB is durable before file garbage removal. A file error is explicit and
	// never rolls back by resurrecting a Run or copying a backup database.
	for _, file := range current.FilesDeleted {
		info, e := os.Lstat(file.Path)
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() || info.Size() != file.Size || info.ModTime().UnixNano() != file.ModifiedNS || info.Mode().String() != file.Mode {
			return fmt.Errorf("OFFLINE_FILE_CHANGED: %s", file.Path)
		}
		if err = os.Remove(file.Path); err != nil {
			return err
		}
	}
	sort.Slice(current.DirectoriesDeleted, func(i, j int) bool {
		return len(current.DirectoriesDeleted[i].Path) > len(current.DirectoriesDeleted[j].Path)
	})
	for _, directory := range current.DirectoriesDeleted {
		if err = os.Remove(directory.Path); err != nil {
			return err
		}
	}
	if _, err = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	return syncStateDirectory(current.StateRoot)
}
