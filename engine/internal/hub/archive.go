package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	engineclient "dev.vilox/engine/internal/client"

	"dev.vilox/engine/internal/contracts"
)

type engineOperationError struct{ contracts.APIError }

func (e *engineOperationError) Error() string { return e.Code }

// A request.status transport/API error is not the completed original operation.
type completedArchiveError struct{ contracts.APIError }

func (e *completedArchiveError) Error() string { return e.Code }

// ArchiveDiagnostic reports owned, durable but unresolved archival work. It
// is separate from a Run verdict and does not stop other device scheduling.
type ArchiveDiagnostic struct {
	ProjectID    string `json:"projectId"`
	TaskID       string `json:"taskId"`
	LeaseID      string `json:"leaseId"`
	RunID        string `json:"runId"`
	Stage        string `json:"stage"`
	RequestID    string `json:"requestId"`
	Code         string `json:"code"`
	ObservedCode string `json:"observedCode"`
}
type archiveUnsettled struct {
	Diagnostic ArchiveDiagnostic
	Cause      error
}

func (e *archiveUnsettled) Error() string { return e.Diagnostic.Code + ": " + e.Cause.Error() }
func (e *archiveUnsettled) Unwrap() error { return e.Cause }
func unsettledArchive(j archiveJournal, stage string, cause error) error {
	request, code := j.ExportRequestID, "HUB_ARCHIVE_EXPORT_UNCONFIRMED"
	if stage == "close" {
		request, code = j.CloseRequestID, "HUB_ARCHIVE_CLOSURE_UNCONFIRMED"
	}
	observed := "TRANSPORT_OR_RECEIPT_UNCONFIRMED"
	var operation *engineOperationError
	var completed *completedArchiveError
	if errors.As(cause, &operation) {
		observed = operation.Code
	} else if errors.As(cause, &completed) {
		observed = completed.Code
	} else if stage == "export" && j.ExportError != "" {
		observed = j.ExportError
	}
	return &archiveUnsettled{ArchiveDiagnostic{ProjectID: j.Scope.Project, TaskID: j.Scope.Task, LeaseID: j.Scope.Lease, RunID: j.Scope.Run, Stage: stage, RequestID: request, Code: code, ObservedCode: observed}, cause}
}
func (a *Agent) noteArchiveUnsettled(err error) bool {
	var pending *archiveUnsettled
	if !errors.As(err, &pending) {
		return false
	}
	for _, d := range a.Diagnostics {
		if d == pending.Diagnostic {
			return true
		}
	}
	a.Diagnostics = append(a.Diagnostics, pending.Diagnostic)
	return true
}

// The credential fingerprint binds the enrolled machine without storing its token.
type archiveScope struct {
	Hub, Team, AgentCredential, Project, Task, Lease, Run, Workspace, Definition, EngineSocket string
}
type archiveJournal struct {
	Version         int                             `json:"version"`
	Scope           archiveScope                    `json:"scope"`
	ExportRequestID string                          `json:"exportRequestId"`
	Archive         *contracts.ReportArchive        `json:"archive,omitempty"`
	ExportError     string                          `json:"exportError,omitempty"`
	ExportFailure   *contracts.ExportFailureReceipt `json:"exportFailure,omitempty"`
	Artifact        *Artifact                       `json:"artifact,omitempty"`
	CloseRequestID  string                          `json:"closeRequestId,omitempty"`
	CloseAttempted  bool                            `json:"closeAttempted"`
	Closed          bool                            `json:"closed"`
}

func (a *Agent) archiveScope(t Task) archiveScope {
	return archiveScope{Hub: a.Hub.URL, Team: a.Config.TeamID, AgentCredential: digest([]byte(a.Hub.Token)), Project: t.ProjectID, Task: t.ID, Lease: t.Lease.ID, Run: t.Lease.RunID, Workspace: t.Lease.WorkspaceID, Definition: t.Lease.DefinitionHash, EngineSocket: a.Config.EngineSocket}
}

// One original Hub lease/Run has one intent. A changed local deployment or
// Engine socket must fail the exact scope comparison, not create another export.
func archiveJournalName(scope archiveScope) string {
	scope.Workspace, scope.Definition, scope.EngineSocket = "", "", ""
	return digest(encode(scope)) + ".json"
}

func (a *Agent) archiveDirectory() (string, error) {
	if !filepath.IsAbs(a.StateRoot) {
		return "", fail("HUB_ARCHIVE_STATE_ROOT_REQUIRED")
	}
	info, err := os.Lstat(a.StateRoot)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", fail("HUB_ARCHIVE_STATE_ROOT_PRIVATE_REQUIRED")
	}
	dir := filepath.Join(a.StateRoot, "report-archives")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err = os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", fail("HUB_ARCHIVE_STATE_ROOT_PRIVATE_REQUIRED")
	}
	// Also persist a newly created report-archives directory in its parent;
	// syncing only the intent's immediate directory would miss this link.
	parent, err := os.Open(a.StateRoot)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if err = parent.Sync(); err != nil {
		return "", err
	}
	return dir, nil
}

// create uses a fully fsynced inode and an exclusive link. Only the durable
// create winner may send report.export; even a crash before sending is unknown.
func writeArchiveJournal(path string, j archiveJournal, create bool) (bool, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".intent-")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(encode(j)); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	if create {
		err = os.Link(f.Name(), path)
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
	} else {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return false, err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	defer d.Close()
	return true, d.Sync()
}

// Journal recovery validates syntax without a fresh-time test: old intent IDs
// remain original readback identities even after Engine resubmission expires.
func validArchiveRequestID(id string) bool {
	parts := strings.SplitN(id, ":", 2)
	if len(parts) != 2 || len(parts[1]) < 16 {
		return false
	}
	_, err := strconv.ParseInt(parts[0], 10, 64)
	return err == nil
}
func completeArchiveScope(scope archiveScope) bool {
	return scope.Hub != "" && scope.Team != "" && scope.AgentCredential != "" && scope.Project != "" && scope.Task != "" && scope.Lease != "" && scope.Run != "" && scope.Workspace != "" && scope.Definition != "" && filepath.IsAbs(scope.EngineSocket)
}

func readArchiveJournal(path string) (archiveJournal, error) {
	var j archiveJournal
	info, err := os.Lstat(path)
	if err != nil {
		return j, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return j, fail("HUB_ARCHIVE_JOURNAL_INVALID")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return j, err
	}
	if err = contracts.DecodeJSON(b, &j); err != nil || j.Version != 1 || !validArchiveRequestID(j.ExportRequestID) || !validArchiveRequestID(j.CloseRequestID) || j.ExportRequestID == j.CloseRequestID || !completeArchiveScope(j.Scope) || filepath.Base(path) != archiveJournalName(j.Scope) {
		return j, fail("HUB_ARCHIVE_JOURNAL_INVALID")
	}
	return j, nil
}
func (a *Agent) openArchiveJournal(t Task) (string, archiveJournal, bool, error) {
	dir, err := a.archiveDirectory()
	if err != nil {
		return "", archiveJournal{}, false, err
	}
	scope := a.archiveScope(t)
	path := filepath.Join(dir, archiveJournalName(scope))
	j := archiveJournal{Version: 1, Scope: scope, ExportRequestID: engineclient.RequestID(), CloseRequestID: engineclient.RequestID()}
	fresh, err := writeArchiveJournal(path, j, true)
	if err != nil || fresh {
		return path, j, fresh, err
	}
	j, err = readArchiveJournal(path)
	if err == nil && j.Scope != scope {
		err = fail("HUB_ARCHIVE_SCOPE_MISMATCH")
	}
	return path, j, false, err
}

func originalResult(raw []byte) (json.RawMessage, error) {
	status, err := readTyped[contracts.RequestStatus](raw, "RequestStatus")
	if err != nil {
		return nil, err
	}
	if status.Status != "complete" || status.Result == nil {
		return nil, fail("HUB_ENGINE_REQUEST_UNCONFIRMED")
	}
	reply, err := readTyped[contracts.APIResponse](encode(status.Result), "APIResponse")
	if err != nil {
		return nil, err
	}
	if reply.Error.Code != "" {
		return nil, &completedArchiveError{reply.Error}
	}
	if reply.Result == nil {
		return nil, fail("HUB_ENGINE_REQUEST_UNCONFIRMED")
	}
	return encode(reply.Result), nil
}
func (a *Agent) originalArchiveCall(ctx context.Context, j archiveJournal, method, request string) (json.RawMessage, error) {
	raw, err := a.Engine.Call(ctx, "request.status", j.Scope.Workspace, id("archive_readback"), map[string]any{"method": method, "requestId": request})
	if err != nil {
		return nil, err
	}
	return originalResult(raw)
}
func pinArchive(path string, j *archiveJournal, raw []byte) error {
	archive, err := readTyped[contracts.ReportArchive](raw, "ReportArchive")
	if err != nil {
		return unsettledArchive(*j, "export", err)
	}
	// Keep the observed resource even when its Run is foreign, so that the
	// creator can close it. It must never be attached to the requested task.
	j.Archive = &archive
	_, err = writeArchiveJournal(path, *j, false)
	return err
}
func observeExportFailure(path string, j *archiveJournal, apiErr contracts.APIError) error {
	previous := encode(*j)
	j.ExportError = apiErr.Code
	var data map[string]json.RawMessage
	if json.Unmarshal(encode(apiErr.Data), &data) == nil {
		raw := data["reportExport"]
		var fields map[string]json.RawMessage
		var receipt contracts.ExportFailureReceipt
		if json.Unmarshal(raw, &fields) == nil && (string(fields["retired"]) == "true" || string(fields["retired"]) == "false") && json.Unmarshal(raw, &receipt) == nil && receipt.RunID == j.Scope.Run && (receipt.Retired || receipt.ArchiveID != "") {
			j.ExportFailure = &receipt
			j.Closed = receipt.Retired
		}
	}
	if !bytes.Equal(previous, encode(*j)) {
		if _, err := writeArchiveJournal(path, *j, false); err != nil {
			return err
		}
	}
	if j.ExportFailure != nil {
		return &completedArchiveError{apiErr}
	}
	return unsettledArchive(*j, "export", &completedArchiveError{apiErr})
}

func (a *Agent) obtainArchive(ctx context.Context, path string, j *archiveJournal, fresh bool) error {
	if j.Archive != nil {
		return nil
	}
	if j.ExportFailure != nil {
		return &completedArchiveError{contracts.APIError{Code: j.ExportError, Message: j.ExportError}}
	}
	var raw json.RawMessage
	var err error
	if fresh {
		raw, err = a.Engine.Call(ctx, "report.export", j.Scope.Workspace, j.ExportRequestID, map[string]any{"runId": j.Scope.Run})
		if err != nil {
			var known *engineOperationError
			if errors.As(err, &known) {
				return observeExportFailure(path, j, known.APIError)
			}
			raw, err = a.originalArchiveCall(ctx, *j, "report.export", j.ExportRequestID)
		}
	} else {
		raw, err = a.originalArchiveCall(ctx, *j, "report.export", j.ExportRequestID)
	}
	if err != nil {
		var known *completedArchiveError
		if errors.As(err, &known) {
			return observeExportFailure(path, j, known.APIError)
		}
		return unsettledArchive(*j, "export", err)
	}
	return pinArchive(path, j, raw)
}

func (a *Agent) closeReportArchive(ctx context.Context, path string, j *archiveJournal) error {
	if j.Closed {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	archiveID := ""
	if j.Archive != nil {
		archiveID = j.Archive.ArchiveID
	} else if j.ExportFailure != nil {
		archiveID = j.ExportFailure.ArchiveID
	}
	if archiveID == "" {
		return unsettledArchive(*j, "export", fail("REPORT_EXPORT_DESCRIPTOR_NOT_OBSERVED"))
	}
	var raw json.RawMessage
	var err error
	if !j.CloseAttempted {
		j.CloseAttempted = true
		if _, err = writeArchiveJournal(path, *j, false); err != nil {
			return err
		}
		raw, err = a.Engine.Call(ctx, "report.exportClose", j.Scope.Workspace, j.CloseRequestID, map[string]any{"archiveId": archiveID})
		if err != nil {
			raw, err = a.originalArchiveCall(ctx, *j, "report.exportClose", j.CloseRequestID)
		}
	} else {
		raw, err = a.originalArchiveCall(ctx, *j, "report.exportClose", j.CloseRequestID)
	}
	if err != nil {
		return unsettledArchive(*j, "close", err)
	}
	var receipt struct {
		Closed bool `json:"closed"`
	}
	if err = contracts.DecodeJSON(raw, &receipt); err != nil || !receipt.Closed {
		return unsettledArchive(*j, "close", fail("HUB_ARCHIVE_CLOSE_RECEIPT_INVALID"))
	}
	j.Closed = true
	_, err = writeArchiveJournal(path, *j, false)
	return err
}

// archiveReport leaves the sealed Run untouched. The second error records
// evidence failure; the third reports fatal journal/ownership failure. Owned
// unsettled archive work is exposed through Diagnostics and never blocks peers.
func (a *Agent) archiveReport(ctx context.Context, t Task, run contracts.Run) (artifact Artifact, archiveErr, fatalErr error) {
	if err := ctx.Err(); err != nil {
		return artifact, err, nil
	}
	path, j, fresh, err := a.openArchiveJournal(t)
	if err != nil {
		var missing *Error
		if errors.As(err, &missing) && missing.Code == "HUB_ARCHIVE_STATE_ROOT_REQUIRED" {
			return artifact, err, nil
		}
		return artifact, err, err
	}
	defer func() {
		if err := a.closeReportArchive(ctx, path, &j); err != nil {
			archiveErr = errors.Join(archiveErr, err)
			if !a.noteArchiveUnsettled(err) {
				fatalErr = errors.Join(fatalErr, err)
			}
		}
	}()
	if err = a.obtainArchive(ctx, path, &j, fresh); err != nil {
		var pending *archiveUnsettled
		var completed *completedArchiveError
		if errors.As(err, &pending) || errors.As(err, &completed) && j.ExportFailure != nil {
			return artifact, err, nil
		}
		return artifact, err, err
	}
	if j.Archive.RunID != run.RunID {
		return artifact, fail("HUB_ENGINE_RUN_MISMATCH"), nil
	}
	if j.Artifact != nil {
		return *j.Artifact, nil, nil
	}
	data, err := a.readReportArchive(ctx, j, run)
	if err != nil {
		return artifact, err, nil
	}
	err = a.call(ctx, t.ProjectID, "artifacts.put", t.Lease.ID+"_trace", map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID, "name": "trace.zip", "contentType": "application/zip", "body": base64.StdEncoding.EncodeToString(data)}, &artifact)
	if err != nil {
		// A committed upload may have lost its HTTP reply. Read its private
		// original receipt before closing the Engine download, never fabricate
		// success from a transport error or upload different bytes under that ID.
		var receipt struct {
			Response *Response `json:"response"`
		}
		if readErr := a.call(ctx, t.ProjectID, "requests.get", id("archive_upload_readback"), map[string]any{"requestId": t.Lease.ID + "_trace"}, &receipt); readErr != nil || receipt.Response == nil {
			return Artifact{}, err, nil
		}
		response := receipt.Response
		if response.Protocol != Protocol || response.RequestID != t.Lease.ID+"_trace" || response.Error != nil || valid(a.Hub.schemas.methods["artifacts.put"].result, response.Result) != nil {
			return Artifact{}, err, nil
		}
		if decodeErr := json.Unmarshal(response.Result, &artifact); decodeErr != nil {
			return Artifact{}, decodeErr, nil
		}
	}
	if artifact.TaskID != t.ID || artifact.Name != "trace.zip" || artifact.ContentType != "application/zip" || artifact.Size != j.Archive.ByteLength || artifact.SHA256 != j.Archive.Sha256 {
		return Artifact{}, fail("HUB_ARCHIVE_ARTIFACT_MISMATCH"), nil
	}
	j.Artifact = &artifact
	_, err = writeArchiveJournal(path, j, false)
	return artifact, err, err
}
func (a *Agent) readReportArchive(ctx context.Context, j archiveJournal, run contracts.Run) ([]byte, error) {
	archive := j.Archive
	var body bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		raw, err := a.Engine.Call(ctx, "report.exportRead", j.Scope.Workspace, id("archive_chunk"), map[string]any{"archiveId": archive.ArchiveID, "offset": offset})
		if err != nil {
			return nil, err
		}
		chunk, err := readTyped[contracts.ReportArchiveChunk](raw, "ReportArchiveChunk")
		if err != nil {
			return nil, err
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Base64)
		size := min(archive.ChunkBytes, archive.ByteLength-offset)
		if err != nil || chunk.ArchiveID != archive.ArchiveID || chunk.Offset != offset || chunk.ByteLength != archive.ByteLength || int64(len(data)) != size || digest(data) != chunk.Sha256 || chunk.Eof != (offset+size == archive.ByteLength) {
			return nil, fail("HUB_ARCHIVE_CHUNK_INVALID")
		}
		body.Write(data)
		offset += size
	}
	if digest(body.Bytes()) != archive.Sha256 {
		return nil, fail("HUB_ARCHIVE_HASH_MISMATCH")
	}
	if err := validateReportZIP(ctx, body.Bytes(), j.Scope, run); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// This reads the existing Engine ZIP; it never creates or repackages a ZIP.
func validateReportZIP(ctx context.Context, body []byte, scope archiveScope, run contracts.Run) error {
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return fail("HUB_ARCHIVE_ZIP_INVALID")
	}
	files := map[string]*zip.File{}
	for _, f := range z.File {
		if files[f.Name] != nil {
			return fail("HUB_ARCHIVE_ZIP_INVALID")
		}
		files[f.Name] = f
	}
	read := func(name string) ([]byte, error) {
		f := files[name]
		if f == nil {
			return nil, fail("HUB_ARCHIVE_ZIP_INVALID")
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, contracts.RPCResponseBytes+1))
	}
	raw, err := read("report.json")
	if err != nil || len(raw) > contracts.RPCResponseBytes {
		return fail("HUB_ARCHIVE_ZIP_INVALID")
	}
	report, err := readTyped[contracts.RunReport](raw, "RunReport")
	if err != nil {
		return err
	}
	if report.WorkspaceID != scope.Workspace || report.Run.RunID != run.RunID || report.Run.WorkspaceID != run.WorkspaceID || report.Run.DefinitionHash != run.DefinitionHash || len(report.Run.DeviceIDs) != 1 || report.Run.DeviceIDs[0] != run.DeviceIDs[0] || !bytes.Equal(encode(report.Run), encode(run)) {
		return fail("HUB_ENGINE_RUN_MISMATCH")
	}
	raw, err = read("manifest.json")
	if err != nil || len(raw) > contracts.RPCResponseBytes {
		return fail("HUB_ARCHIVE_ZIP_INVALID")
	}
	var manifest struct {
		RunID   string            `json:"runId"`
		Objects map[string]string `json:"objects"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil || manifest.RunID != run.RunID || manifest.Objects["report.json"] == "" || manifest.Objects["index.html"] == "" || len(manifest.Objects)+1 != len(files) {
		return fail("HUB_ARCHIVE_ZIP_INVALID")
	}
	for name, expected := range manifest.Objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := files[name]
		if f == nil {
			return fail("HUB_ARCHIVE_ZIP_INVALID")
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, r)
		closeErr := r.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != expected {
			return fail("HUB_ARCHIVE_HASH_MISMATCH")
		}
	}
	return nil
}

// Finished tasks are not returned by tasks.owned. Keep their export resources
// visible after restart and reconcile only their original export/close IDs.
func (a *Agent) recoverArchiveClosures(ctx context.Context) error {
	if a.StateRoot == "" {
		return nil
	} // A task reports the missing root as evidenceFailure before export.
	dir, err := a.archiveDirectory()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		j, err := readArchiveJournal(path)
		if err != nil {
			return err
		}
		binding, ok := a.Config.Projects[j.Scope.Project]
		if j.Scope.Hub != a.Hub.URL || j.Scope.Team != a.Config.TeamID || j.Scope.AgentCredential != digest([]byte(a.Hub.Token)) || j.Scope.EngineSocket != a.Config.EngineSocket || !ok || j.Scope.Workspace != binding.WorkspaceID {
			continue
		}
		if j.Closed {
			continue
		}
		var task Task
		if err = a.call(ctx, j.Scope.Project, "tasks.get", id("archive_owner"), map[string]any{"taskId": j.Scope.Task}, &task); err != nil {
			return err
		}
		if task.Lease == nil || a.archiveScope(task) != j.Scope {
			return fail("HUB_ARCHIVE_SCOPE_MISMATCH")
		}
		if task.State != "finished" {
			continue
		}
		if err = a.obtainArchive(ctx, path, &j, false); err != nil {
			if a.noteArchiveUnsettled(err) {
				continue
			}
			var completed *completedArchiveError
			if !errors.As(err, &completed) || j.ExportFailure == nil {
				return err
			}
		}
		if err = a.closeReportArchive(ctx, path, &j); err != nil {
			if a.noteArchiveUnsettled(err) {
				continue
			}
			return err
		}
	}
	return nil
}
