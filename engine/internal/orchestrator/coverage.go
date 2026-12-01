package orchestrator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func sameReportJSON(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}

func coverageKey(workspace, id string) string {
	raw, _ := json.Marshal([]string{workspace, id})
	return digest.Hash(raw)
}

func coverageRevisionKey(workspace, id string, revision int64) string {
	return coverageKey(workspace, id) + ":" + strconv.FormatInt(revision, 10)
}

// The project file is the editable authority. These methods only index exact
// author bytes and retain extracted source snapshots; they never author cases.
func (o *Orchestrator) PreviewCoverage(ctx context.Context, workspace, path string) (contracts.CoveragePreview, error) {
	preview, _, _, err := o.previewCoverage(ctx, workspace, path)
	return preview, err
}

func (o *Orchestrator) ImportCoverage(ctx context.Context, workspace, path, sourceHash string, expectedRevision int64) (contracts.CoverageRevision, error) {
	preview, guard, headRevision, err := o.previewCoverage(ctx, workspace, path)
	if err != nil {
		return contracts.CoverageRevision{}, err
	}
	if preview.SourceHash != sourceHash {
		return contracts.CoverageRevision{}, errors.New("COVERAGE_SOURCE_CHANGED")
	}
	if expectedRevision < 0 || expectedRevision >= 9007199254740991 || preview.BaseRevision != expectedRevision {
		return contracts.CoverageRevision{}, errors.New("COVERAGE_REVISION_CONFLICT")
	}
	// Source reading can take time. Recheck the author file immediately before
	// the CAS; changed bytes never publish the earlier preview under a new head.
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.CoverageRevision{}, err
	}
	raw, err := coverageProjectFile(ctx, w.Root, path, maxContextFileBytes)
	if err != nil {
		return contracts.CoverageRevision{}, err
	}
	if digest.Hash(raw) != sourceHash {
		return contracts.CoverageRevision{}, errors.New("COVERAGE_SOURCE_CHANGED")
	}
	revision := contracts.CoverageRevision{
		CoverageID: preview.CoverageID, WorkspaceID: workspace,
		Revision: expectedRevision + 1, PreviousRevision: expectedRevision,
		SourcePath: preview.SourcePath, SourceHash: sourceHash, CreatedAt: store.Now(),
		Manifest: preview.Manifest, Cells: preview.Cells, Delta: preview.Delta, Documents: preview.Documents,
	}
	head := store.Doc{Kind: "coverage_head", ID: coverageKey(workspace, revision.CoverageID), Workspace: workspace, Value: coverageSummary(revision)}
	if expectedRevision == 0 {
		head.CreateOnly = true
	} else {
		head.Expected = &headRevision
	}
	err = o.Store.Batch(ctx, []store.Doc{guard, head, {
		Kind: "coverage_revision", ID: coverageRevisionKey(workspace, revision.CoverageID, revision.Revision),
		Workspace: workspace, Value: revision, CreateOnly: true,
	}}, "coverage.imported", revision.CoverageID, map[string]any{"coverageId": revision.CoverageID, "revision": revision.Revision})
	if errors.Is(err, store.ErrConflict) {
		err = errors.New("COVERAGE_REVISION_CONFLICT")
	}
	if err != nil {
		return contracts.CoverageRevision{}, err
	}
	return revision, nil
}

func coverageSummary(revision contracts.CoverageRevision) contracts.CoverageAssetSummary {
	return contracts.CoverageAssetSummary{
		CoverageID: revision.CoverageID, Title: revision.Manifest.Title, Revision: revision.Revision,
		SourcePath: revision.SourcePath, SourceHash: revision.SourceHash, CreatedAt: revision.CreatedAt,
		Requirements: int64(len(revision.Manifest.Requirements)), Cells: int64(len(revision.Cells)),
	}
}

func (o *Orchestrator) CoverageAssets(ctx context.Context, workspace string) ([]contracts.CoverageAssetSummary, error) {
	if _, err := o.Workspace(ctx, workspace); err != nil {
		return nil, err
	}
	values, err := o.Store.List(ctx, "coverage_head", workspace)
	if err != nil {
		return nil, err
	}
	result := []contracts.CoverageAssetSummary{}
	for _, raw := range values {
		var summary contracts.CoverageAssetSummary
		if contracts.DecodeJSON(raw, &summary) != nil || contracts.Validate("CoverageAssetSummary", summary) != nil {
			return nil, errors.New("COVERAGE_REVISION_INVALID")
		}
		result = append(result, summary)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CoverageID < result[j].CoverageID })
	return result, nil
}

func (o *Orchestrator) coverageRevision(ctx context.Context, workspace, id string, revision int64) (contracts.CoverageRevision, error) {
	if revision == 0 {
		var head contracts.CoverageAssetSummary
		if _, err := o.Store.GetInWorkspace(ctx, "coverage_head", coverageKey(workspace, id), workspace, &head); err != nil {
			return contracts.CoverageRevision{}, err
		}
		if head.CoverageID != id || head.Revision < 1 {
			return contracts.CoverageRevision{}, errors.New("COVERAGE_REVISION_INVALID")
		}
		revision = head.Revision
	}
	var value contracts.CoverageRevision
	if _, err := o.Store.GetInWorkspace(ctx, "coverage_revision", coverageRevisionKey(workspace, id, revision), workspace, &value); err != nil {
		return value, err
	}
	if value.WorkspaceID != workspace || value.CoverageID != id || value.Revision != revision || value.PreviousRevision != revision-1 || contracts.Validate("CoverageRevision", value) != nil {
		return value, errors.New("COVERAGE_REVISION_INVALID")
	}
	return value, nil
}

func coverageProjectFile(ctx context.Context, rootPath, path string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(path) || strings.ContainsRune(path, '\x00') {
		return nil, errors.New("COVERAGE_PATH_INVALID")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, errors.New("COVERAGE_SOURCE_READ_FAILED")
	}
	defer root.Close()
	file, err := root.Open(path)
	if err != nil {
		return nil, errors.New("COVERAGE_SOURCE_READ_FAILED")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("COVERAGE_SOURCE_MUST_BE_FILE")
	}
	if info.Size() > limit {
		file.Close()
		return nil, errors.New("COVERAGE_BUDGET_EXCEEDED")
	}
	raw, readErr := io.ReadAll(io.LimitReader(contextArchiveReader{ctx: ctx, reader: file}, limit+1))
	closeErr := file.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if readErr != nil || closeErr != nil {
		return nil, errors.New("COVERAGE_SOURCE_READ_FAILED")
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("COVERAGE_BUDGET_EXCEEDED")
	}
	return raw, nil
}

// A JSON decoder normally overwrites duplicate keys. Validate the bounded
// token stream first so conflicting author declarations cannot disappear.
func coverageManifest(raw []byte) (contracts.CoverageManifest, error) {
	var manifest contracts.CoverageManifest
	if !utf8.Valid(raw) {
		return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	tokens := 0
	next := func() (json.Token, error) {
		tokens++
		if tokens > maxContextDocumentNodes*4 {
			return nil, errors.New("COVERAGE_BUDGET_EXCEEDED")
		}
		return decoder.Token()
	}
	var read func(int) error
	read = func(depth int) error {
		token, err := next()
		if err != nil {
			return err
		}
		delimiter, container := token.(json.Delim)
		if !container {
			return nil
		}
		if depth >= maxContextDocumentDepth {
			return errors.New("COVERAGE_BUDGET_EXCEEDED")
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				token, err := next()
				if err != nil {
					return err
				}
				key, ok := token.(string)
				if !ok || seen[key] {
					return errors.New("COVERAGE_MANIFEST_INVALID")
				}
				seen[key] = true
				if err := read(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := read(depth + 1); err != nil {
					return err
				}
			}
		default:
			return errors.New("COVERAGE_MANIFEST_INVALID")
		}
		_, err = next()
		return err
	}
	if err := read(0); err != nil {
		if err.Error() == "COVERAGE_BUDGET_EXCEEDED" {
			return manifest, err
		}
		return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
	}
	var value any
	if contracts.DecodeJSON(raw, &value) != nil || contracts.Validate("CoverageManifest", value) != nil || contracts.DecodeJSON(raw, &manifest) != nil {
		return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
	}
	if strings.TrimSpace(manifest.ID) == "" {
		return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
	}
	sources := map[string]bool{}
	for _, source := range manifest.Sources {
		if strings.TrimSpace(source.ID) == "" {
			return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
		}
		if sources[source.ID] {
			return manifest, errors.New("COVERAGE_MANIFEST_DUPLICATE_ID")
		}
		sources[source.ID] = true
	}
	parents := map[string]string{}
	for _, requirement := range manifest.Requirements {
		if strings.TrimSpace(requirement.ID) == "" || strings.TrimSpace(requirement.SourceID) == "" || requirement.ParentID != "" && strings.TrimSpace(requirement.ParentID) == "" {
			return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
		}
		if _, exists := parents[requirement.ID]; exists {
			return manifest, errors.New("COVERAGE_MANIFEST_DUPLICATE_ID")
		}
		parents[requirement.ID] = requirement.ParentID
		if !sources[requirement.SourceID] {
			return manifest, errors.New("COVERAGE_MANIFEST_SOURCE_REF_INVALID")
		}
		variants := map[string]bool{}
		for _, variant := range requirement.Variants {
			if strings.TrimSpace(variant.ID) == "" {
				return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
			}
			if variants[variant.ID] {
				return manifest, errors.New("COVERAGE_MANIFEST_DUPLICATE_ID")
			}
			variants[variant.ID] = true
			if variant.Readiness != "ready" && strings.TrimSpace(variant.Reason) == "" {
				return manifest, errors.New("COVERAGE_READINESS_REASON_REQUIRED")
			}
			for _, binding := range variant.Bindings {
				if strings.TrimSpace(binding.TestID) == "" {
					return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
				}
				for _, id := range binding.ObligationIDs {
					if strings.TrimSpace(id) == "" {
						return manifest, errors.New("COVERAGE_MANIFEST_INVALID")
					}
				}
			}
		}
	}
	done := map[string]bool{}
	for id := range parents {
		path, visiting := []string{}, map[string]bool{}
		for current := id; current != "" && !done[current]; current = parents[current] {
			if _, exists := parents[current]; !exists {
				return manifest, errors.New("COVERAGE_MANIFEST_PARENT_INVALID")
			}
			if visiting[current] {
				return manifest, errors.New("COVERAGE_MANIFEST_PARENT_CYCLE")
			}
			visiting[current] = true
			path = append(path, current)
		}
		for _, current := range path {
			done[current] = true
		}
	}
	return manifest, nil
}

type coverageDocumentRead struct {
	document *contracts.CoverageDocument
	issue    string
}

type coverageDocuments struct {
	reads map[string]coverageDocumentRead
	bytes int
}

func (o *Orchestrator) coverageDocument(ctx context.Context, workspace, path string, documents *coverageDocuments) (coverageDocumentRead, error) {
	if value, exists := documents.reads[path]; exists {
		return value, nil
	}
	if len(documents.reads) >= maxContextFiles {
		return coverageDocumentRead{}, errors.New("COVERAGE_BUDGET_EXCEEDED")
	}
	value := coverageDocumentRead{}
	bundle, err := o.LoadContext(ctx, workspace, []string{path})
	if ctx.Err() != nil {
		return value, ctx.Err()
	}
	if err != nil {
		value.issue = "COVERAGE_DOCUMENT_UNAVAILABLE"
	} else if len(bundle.Documents) != 1 {
		return value, errors.New("COVERAGE_REVISION_INVALID")
	} else {
		document := bundle.Documents[0]
		documents.bytes += len(document.Text)
		if documents.bytes > maxContextBytes {
			return value, errors.New("COVERAGE_BUDGET_EXCEEDED")
		}
		value.document = &contracts.CoverageDocument{Path: document.Path, Sha256: document.SHA256, Text: document.Text}
	}
	documents.reads[path] = value
	return value, nil
}

type coverageFrozenDefinition struct {
	definition workersup.Definition
	snapshot   workersup.Snapshot
	issue      string
}

func (o *Orchestrator) coverageDefinition(ctx context.Context, workspace, hash string) (coverageFrozenDefinition, error) {
	value := coverageFrozenDefinition{}
	_, err := o.Store.GetInWorkspace(ctx, "definition", hash, workspace, &value.definition)
	if errors.Is(err, store.ErrNotFound) {
		value.issue = "COVERAGE_DEFINITION_UNAVAILABLE"
		return value, nil
	}
	if err != nil {
		return value, err
	}
	d := value.definition
	if d.WorkspaceID != workspace || d.DefinitionHash != hash || workersup.DefinitionIdentity(workspace, d.SnapshotHash, d.Config["frozenInstallArtifacts"]) != hash || filepath.Clean(d.SnapshotPath) != filepath.Join(o.Store.Root, "definitions", hash, "snapshot.json") {
		value.issue = "COVERAGE_DEFINITION_MISMATCH"
		return value, nil
	}
	raw, err := coverageProjectFile(ctx, o.Store.Root, filepath.Join("definitions", hash, "snapshot.json"), 64<<20)
	if ctx.Err() != nil {
		return value, ctx.Err()
	}
	if err != nil || digest.Hash(raw) != d.SnapshotHash {
		value.issue = "COVERAGE_SNAPSHOT_UNAVAILABLE"
		return value, nil
	}
	value.snapshot, err = workersup.VerifySnapshot(raw)
	if err != nil || !sameReportJSON(d.Manifest, value.snapshot.Manifest) {
		value.issue = "COVERAGE_DEFINITION_MISMATCH"
		return value, nil
	}
	bundle, err := base64.StdEncoding.Strict().DecodeString(value.snapshot.Bundle)
	if err != nil || digest.Hash(bundle) != value.snapshot.BundleHash {
		value.issue = "COVERAGE_DEFINITION_MISMATCH"
		return value, nil
	}
	for _, asset := range value.snapshot.Assets {
		body, err := base64.StdEncoding.Strict().DecodeString(asset.Base64)
		if err != nil || digest.Hash(body) != asset.Hash {
			value.issue = "COVERAGE_ASSET_MISMATCH"
			return value, nil
		}
	}
	return value, nil
}

func coverageIssue(cell *contracts.CoverageCell, code, message, readiness string) {
	cell.Issues = append(cell.Issues, contracts.CoverageIssue{Code: code, Message: message})
	if readiness == "conflict" || cell.Readiness == "ready" {
		cell.Readiness, cell.Reason = readiness, message
	}
}

func coverageBindingTest(cell contracts.CoverageCell, binding contracts.CoverageBinding, frozen coverageFrozenDefinition) (workersup.ManifestTest, bool, string) {
	if frozen.issue != "" {
		return workersup.ManifestTest{}, false, frozen.issue
	}
	var found *workersup.ManifestTest
	for index := range frozen.snapshot.Manifest {
		candidate := &frozen.snapshot.Manifest[index]
		if candidate.TestID == binding.TestID {
			if found != nil {
				return workersup.ManifestTest{}, false, "COVERAGE_TEST_IDENTITY_MISMATCH"
			}
			found = candidate
		}
	}
	if found == nil {
		return workersup.ManifestTest{}, false, "COVERAGE_TEST_UNAVAILABLE"
	}
	test := *found
	if len(test.Options.Platforms) > 0 && !contains(test.Options.Platforms, cell.Platform) {
		return test, false, ""
	}
	for key, expected := range cell.Parameters {
		if actual, exists := test.Row[key]; !exists || actual != expected {
			return test, true, "COVERAGE_PARAMETERS_MISMATCH"
		}
	}
	obligations, err := obligations(test)
	if err != nil {
		return test, true, "COVERAGE_OBLIGATION_MISMATCH"
	}
	for _, id := range binding.ObligationIDs {
		found := false
		for _, obligation := range obligations {
			if obligation.ObligationID == id && obligation.Required && contracts.Validate("Obligation", obligation) == nil {
				found = true
			}
		}
		if !found {
			return test, true, "COVERAGE_OBLIGATION_MISMATCH"
		}
	}
	for _, expected := range binding.Assets {
		asset, found := frozen.snapshot.Assets[expected.Path]
		if !found || asset.Path != expected.Path || asset.Hash != expected.Sha256 {
			return test, true, "COVERAGE_ASSET_MISMATCH"
		}
	}
	return test, true, ""
}

func (o *Orchestrator) previewCoverage(ctx context.Context, workspace, path string) (contracts.CoveragePreview, store.Doc, int64, error) {
	result := contracts.CoveragePreview{}
	w, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return result, guard, 0, err
	}
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return result, guard, 0, errors.New("COVERAGE_PATH_INVALID")
	}
	raw, err := coverageProjectFile(ctx, w.Root, path, maxContextFileBytes)
	if err != nil {
		return result, guard, 0, err
	}
	manifest, err := coverageManifest(raw)
	if err != nil {
		return result, guard, 0, err
	}
	result = contracts.CoveragePreview{CoverageID: manifest.ID, SourcePath: filepath.ToSlash(filepath.Clean(path)), SourceHash: digest.Hash(raw), Manifest: manifest, Cells: []contracts.CoverageCell{}, Documents: []contracts.CoverageDocument{}, Delta: contracts.CoverageDelta{Added: []string{}, Changed: []string{}, Retired: []string{}}}
	var head contracts.CoverageAssetSummary
	headRevision, err := o.Store.GetInWorkspace(ctx, "coverage_head", coverageKey(workspace, manifest.ID), workspace, &head)
	previous := contracts.CoverageRevision{Cells: []contracts.CoverageCell{}, Documents: []contracts.CoverageDocument{}}
	if err == nil {
		if head.CoverageID != manifest.ID || head.Revision != headRevision {
			return result, guard, 0, errors.New("COVERAGE_REVISION_INVALID")
		}
		result.BaseRevision = head.Revision
		previous, err = o.coverageRevision(ctx, workspace, manifest.ID, head.Revision)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return result, guard, 0, err
	}
	if err != nil && result.BaseRevision != 0 {
		return result, guard, 0, errors.New("COVERAGE_REVISION_INVALID")
	}
	documents := coverageDocuments{reads: map[string]coverageDocumentRead{}}
	sources, sourceIssues := map[string]contracts.CoverageSource{}, map[string]string{}
	for _, source := range manifest.Sources {
		sources[source.ID] = source
		read, err := o.coverageDocument(ctx, workspace, source.Path, &documents)
		if err != nil {
			return result, guard, 0, err
		}
		if read.issue != "" {
			sourceIssues[source.ID] = read.issue
		} else if read.document.Sha256 != source.Sha256 {
			sourceIssues[source.ID] = "COVERAGE_DOCUMENT_HASH_MISMATCH"
		}
	}
	definitions := map[string]coverageFrozenDefinition{}
	for _, requirement := range manifest.Requirements {
		for _, variant := range requirement.Variants {
			for _, platform := range requirement.Platforms {
				identity, _ := json.Marshal([]string{manifest.ID, requirement.ID, variant.ID, platform})
				cell := contracts.CoverageCell{
					CellID: digest.Hash(identity), RequirementID: requirement.ID, VariantID: variant.ID,
					Title: requirement.Title + " / " + variant.Title, Expected: requirement.Expected,
					SourceID: requirement.SourceID, Source: sources[requirement.SourceID], Locator: requirement.Locator, Platform: platform,
					Parameters: variant.Parameters, Readiness: variant.Readiness, Reason: variant.Reason,
					Bindings: append([]contracts.CoverageBinding{}, variant.Bindings...), StaticProofs: append([]contracts.CoverageStaticProof{}, variant.StaticProofs...), Issues: []contracts.CoverageIssue{},
				}
				if code := sourceIssues[cell.SourceID]; code != "" {
					coverageIssue(&cell, code, "Declared requirement source is unavailable or differs from its declared hash.", "conflict")
				}
				if strings.TrimSpace(cell.Expected) == "" {
					coverageIssue(&cell, "COVERAGE_EXPECTED_REQUIRED", "An explicit expected result is required before execution can establish coverage.", "pending")
				}
				for _, proof := range cell.StaticProofs {
					read, err := o.coverageDocument(ctx, workspace, proof.Path, &documents)
					if err != nil {
						return result, guard, 0, err
					}
					if read.issue != "" {
						coverageIssue(&cell, "COVERAGE_STATIC_PROOF_UNAVAILABLE", "Declared static result artifact cannot be read as a supported document.", "conflict")
					} else if read.document.Sha256 != proof.Sha256 {
						coverageIssue(&cell, "COVERAGE_STATIC_PROOF_HASH_MISMATCH", "Declared static result artifact differs from its declared hash.", "conflict")
					}
				}
				applicable := 0
				for _, binding := range cell.Bindings {
					frozen, exists := definitions[binding.DefinitionHash]
					if !exists {
						frozen, err = o.coverageDefinition(ctx, workspace, binding.DefinitionHash)
						if err != nil {
							return result, guard, 0, err
						}
						definitions[binding.DefinitionHash] = frozen
					}
					_, applies, issue := coverageBindingTest(cell, binding, frozen)
					if issue != "" {
						coverageIssue(&cell, issue, "Frozen binding does not match its definition, required obligations, parameters or assets.", "conflict")
					}
					if applies {
						applicable++
					}
				}
				if applicable == 0 && len(cell.StaticProofs) == 0 {
					coverageIssue(&cell, "COVERAGE_UNMAPPED", "No applicable frozen test is bound to this platform cell.", "pending")
				}
				row, err := json.Marshal(struct {
					Cell     contracts.CoverageCell `json:"cell"`
					ParentID string                 `json:"parentId"`
				}{Cell: cell, ParentID: requirement.ParentID})
				if err != nil {
					return result, guard, 0, err
				}
				cell.RowDigest = digest.Hash(row)
				result.Cells = append(result.Cells, cell)
			}
		}
	}
	old := map[string]contracts.CoverageCell{}
	for _, cell := range previous.Cells {
		old[cell.CellID] = cell
	}
	for _, cell := range result.Cells {
		if before, exists := old[cell.CellID]; !exists {
			result.Delta.Added = append(result.Delta.Added, cell.CellID)
		} else if before.Retired || before.RowDigest != cell.RowDigest {
			result.Delta.Changed = append(result.Delta.Changed, cell.CellID)
		}
		delete(old, cell.CellID)
	}
	for _, cell := range old {
		if !cell.Retired {
			result.Delta.Retired = append(result.Delta.Retired, cell.CellID)
		}
		cell.Retired = true
		result.Cells = append(result.Cells, cell)
	}
	documentIndex := map[string]contracts.CoverageDocument{}
	for _, document := range previous.Documents {
		documentIndex[coverageKey(document.Path, document.Sha256)] = document
	}
	for _, read := range documents.reads {
		if read.document != nil {
			document := *read.document
			documentIndex[coverageKey(document.Path, document.Sha256)] = document
		}
	}
	for _, document := range documentIndex {
		result.Documents = append(result.Documents, document)
	}
	sort.Slice(result.Cells, func(i, j int) bool { return result.Cells[i].CellID < result.Cells[j].CellID })
	sort.Slice(result.Documents, func(i, j int) bool {
		a, b := result.Documents[i], result.Documents[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Sha256 < b.Sha256
	})
	for _, values := range [][]string{result.Delta.Added, result.Delta.Changed, result.Delta.Retired} {
		sort.Strings(values)
	}
	if err := o.checkWorkspaceRevision(ctx, guard); err != nil {
		return result, guard, 0, err
	}
	return result, guard, headRevision, nil
}
