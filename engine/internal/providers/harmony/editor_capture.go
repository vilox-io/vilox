package harmony

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

const editorLayoutLimit = 8 << 20
const (
	editorDevicePortFirst = 41000
	editorDevicePortLast  = 50999
)

type harmonyBootstrap struct {
	providers.NativeBootstrap
	EditorPort       int    `json:"editorPort"`
	EditorSourceHash string `json:"editorSourceHash"`
}
type editorCaptureService struct {
	server   *http.Server
	done     chan struct{}
	cancel   context.CancelFunc
	lane     sync.Mutex
	mu       sync.Mutex
	stopping bool
	calls    sync.WaitGroup
}
type editorCaptureRequest struct {
	PreparationID string `json:"preparationId"`
	DeviceID      string `json:"deviceId"`
	SourceHash    string `json:"sourceHash"`
	RemainingMs   int64  `json:"remainingMs"`
}
type editorCaptureDiagnostic struct {
	Stage    string `json:"stage"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Bytes    *int64 `json:"bytes,omitempty"`
}
type editorCaptureReply struct {
	PreparationID string                   `json:"preparationId"`
	DeviceID      string                   `json:"deviceId"`
	SourceHash    string                   `json:"sourceHash"`
	Settled       bool                     `json:"settled"`
	Layout        json.RawMessage          `json:"editorLayout,omitempty"`
	Failure       *editorCaptureDiagnostic `json:"editorFailure,omitempty"`
}
type editorCaptureJob struct {
	PreparationID string `json:"preparationId"`
	DeviceID      string `json:"deviceId"`
	SourceHash    string `json:"sourceHash"`
	Nonce         string `json:"nonce"`
	ExitCode      *int   `json:"exitCode,omitempty"`
}

func editorJobRoot(job editorCaptureJob) string {
	return "/data/local/tmp/vilox-editor-" + job.PreparationID + "-" + job.Nonce
}
func editorJobsDir(p *Provider, r contracts.PreparationRecord) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "editor-jobs")
}

type editorCarrier struct {
	hostAddress string
	deviceNode  string
	hostNode    string
}

func (p *Provider) editorForward(r contracts.PreparationRecord) (editorCarrier, error) {
	host := providers.BindingInt(r, "harmonyEditorHostPort")
	remote := providers.BindingInt(r, "harmonyEditorDevicePort")
	if !uiTestPreparationID.MatchString(r.PreparationID) || host < 1024 || host > 65535 || remote < editorDevicePortFirst || remote > editorDevicePortLast ||
		!uiTestHash.MatchString(providers.BindingString(r, "harmonyEditorSourceHash")) {
		return editorCarrier{}, errors.New("HARMONY_EDITOR_BINDING_INVALID")
	}
	if err := validateDeviceIdentity(r.BaseDevice); err != nil {
		return editorCarrier{}, err
	}
	return editorCarrier{
		hostAddress: "127.0.0.1:" + strconv.Itoa(host),
		deviceNode:  "tcp:" + strconv.Itoa(remote),
		hostNode:    "tcp:" + strconv.Itoa(host),
	}, nil
}

func (p *Provider) editorPorts(ctx context.Context, d contracts.Device) (map[int]bool, error) {
	raw, err := p.shell(ctx, d, []string{"cat", "/proc/net/tcp", "/proc/net/tcp6"})
	if err != nil {
		return nil, err
	}
	return proxyroute.TCPPorts(raw)
}

func (p *Provider) editorForwardPresent(ctx context.Context, r contracts.PreparationRecord, route editorCarrier) (bool, error) {
	mappings, err := p.proxyInventory(ctx, r.BaseDevice.DebugTarget)
	if err != nil {
		return false, err
	}
	return proxyroute.ReverseMatch(mappings, r.BaseDevice.DebugTarget, route.deviceNode, route.hostNode)
}

func (p *Provider) dispatchEditorForward(ctx context.Context, r contracts.PreparationRecord, route editorCarrier) error {
	_, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "rport", route.deviceNode, route.hostNode}, Timeout: 10 * time.Second})
	return err
}

func (p *Provider) openEditorForward(ctx context.Context, r contracts.PreparationRecord) error {
	route, err := p.editorForward(r)
	if err != nil {
		return err
	}
	present, err := p.editorForwardPresent(ctx, r, route)
	if err != nil {
		return err
	}
	if present {
		return errors.New("HARMONY_EDITOR_FORWARD_ALREADY_PRESENT")
	}
	return p.dispatchEditorForward(ctx, r, route)
}

func (p *Provider) ensureEditorForward(ctx context.Context, r contracts.PreparationRecord) error {
	route, err := p.editorForward(r)
	if err != nil {
		return err
	}
	present, err := p.editorForwardPresent(ctx, r, route)
	if err != nil || present {
		return err
	}
	return p.dispatchEditorForward(ctx, r, route)
}

func (p *Provider) closeEditorForward(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	route, err := p.editorForward(r)
	if err != nil {
		return "", err
	}
	present, err := p.editorForwardPresent(ctx, r, route)
	if err != nil {
		return "", err
	}
	if !present {
		return "harmony-editor-forward-absent:" + r.PreparationID, nil
	}
	_, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "fport", "rm", route.deviceNode, route.hostNode}, Timeout: 10 * time.Second})
	if err != nil {
		return "", err
	}
	return "harmony-editor-forward-closed:" + r.PreparationID, nil
}

func (p *Provider) configureEditor(ctx context.Context, r contracts.PreparationRecord, bootstrap providers.NativeBootstrap) (map[string]any, error) {
	host, err := providers.FreePort()
	if err != nil {
		return nil, err
	}
	ports, err := p.editorPorts(ctx, r.BaseDevice)
	if err != nil {
		return nil, err
	}
	devicePort := 0
	for candidate := editorDevicePortFirst; candidate <= editorDevicePortLast; candidate++ {
		if !ports[candidate] {
			devicePort = candidate
			break
		}
	}
	if devicePort == 0 {
		return nil, errors.New("HARMONY_EDITOR_DEVICE_PORT_EXHAUSTED")
	}
	value := harmonyBootstrap{NativeBootstrap: bootstrap, EditorPort: devicePort, EditorSourceHash: contracts.NativeSourceHashes["harmony"]}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	dir := providers.PreparationDir(p.Registry, r)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "connection.json"), raw, 0600); err != nil {
		return nil, err
	}
	return map[string]any{"harmonyEditorHostPort": host, "harmonyEditorDevicePort": devicePort, "harmonyEditorSourceHash": value.EditorSourceHash}, nil
}
func (p *Provider) startEditorService(r contracts.PreparationRecord) error {
	route, err := p.editorForward(r)
	if err != nil {
		return err
	}
	p.editorMu.Lock()
	defer p.editorMu.Unlock()
	if p.editorServices == nil {
		p.editorServices = map[string]*editorCaptureService{}
	}
	if _, exists := p.editorServices[r.PreparationID]; exists {
		return errors.New("HARMONY_EDITOR_SERVICE_ALREADY_OWNED")
	}
	listener, err := net.Listen("tcp4", route.hostAddress)
	if err != nil {
		return err
	}
	root, cancel := context.WithCancel(context.Background())
	service := &editorCaptureService{done: make(chan struct{}), cancel: cancel}
	service.server = &http.Server{ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { p.serveEditorCapture(root, service, r, w, request) })}
	p.editorServices[r.PreparationID] = service
	go func() { defer close(service.done); _ = service.server.Serve(listener) }()
	return nil
}
func (p *Provider) serveEditorCapture(root context.Context, service *editorCaptureService, r contracts.PreparationRecord, w http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost || request.URL.Path != "/"+r.PreparationID+"/editor-layout" || request.URL.RawQuery != "" {
		http.NotFound(w, request)
		return
	}
	var in editorCaptureRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, request.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.PreparationID != r.PreparationID || in.DeviceID != r.DeviceID ||
		in.SourceHash != providers.BindingString(r, "harmonyEditorSourceHash") || in.RemainingMs < 1 || in.RemainingMs > 2147483647 {
		http.Error(w, "invalid editor request", http.StatusBadRequest)
		return
	}
	service.mu.Lock()
	if service.stopping {
		service.mu.Unlock()
		http.Error(w, "editor source stopping", http.StatusServiceUnavailable)
		return
	}
	service.calls.Add(1)
	service.mu.Unlock()
	defer service.calls.Done()
	// The App's one SDK lane dispatches a single read. Reject overlap rather than
	// queueing it beyond its owning operation deadline.
	if !service.lane.TryLock() {
		http.Error(w, "editor source busy", http.StatusConflict)
		return
	}
	defer service.lane.Unlock()
	ctx, cancel := context.WithTimeout(request.Context(), time.Duration(in.RemainingMs)*time.Millisecond)
	defer cancel()
	stop := context.AfterFunc(root, cancel)
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	result := p.captureEditorLayout(ctx, r)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}
func (p *Provider) captureEditorLayout(ctx context.Context, r contracts.PreparationRecord) (reply editorCaptureReply) {
	reply = editorCaptureReply{PreparationID: r.PreparationID, DeviceID: r.DeviceID, SourceHash: providers.BindingString(r, "harmonyEditorSourceHash")}
	stage := "request_identity"
	defer func() {
		if reply.Layout == nil && reply.Failure == nil {
			reply.Failure = &editorCaptureDiagnostic{Stage: stage}
		}
	}()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		reply.Settled = true
		stage = "request_identity"
		return
	}
	job := editorCaptureJob{PreparationID: r.PreparationID, DeviceID: r.DeviceID, SourceHash: reply.SourceHash, Nonce: hex.EncodeToString(nonce)}
	dir := editorJobsDir(p, r)
	if os.MkdirAll(dir, 0700) != nil {
		reply.Settled = true
		stage = "record"
		return
	}
	local := filepath.Join(dir, job.Nonce+".json")
	raw, _ := json.Marshal(job)
	if err := persistEditorJob(local, raw); err != nil {
		reply.Settled = true
		stage = "record"
		return
	}
	remote := editorJobRoot(job)
	// Normal HDC shell use, outside AbilityDelegator's narrower command API.
	// The exclusive directory is this request's owner. Foreground CLI exit is
	// persisted before replying; losing HDC does not manufacture remote closure.
	script := "set -eu\numask 077\nmkdir " + word(remote) + "\nset +e\n/system/bin/uitest dumpLayout -i -p " + word(remote+"/layout.json") + " >/dev/null 2>/dev/null\ncode=$?\nprintf '%s\\n' \"$code\" > " + word(remote+"/done") + "\n"
	stage = "dump"
	if _, err := p.installationShell(ctx, r.BaseDevice, script); err != nil {
		return
	}
	stage = "exit"
	status, err := p.editorJobExit(ctx, r, job)
	if err != nil {
		return
	}
	job.ExitCode = &status
	defer func() {
		if err := p.settleEditorJob(ctx, r, job, local); err != nil {
			reply.Settled = false
			reply.Layout = nil
			if reply.Failure == nil {
				reply.Failure = &editorCaptureDiagnostic{Stage: "remove"}
			}
		} else {
			reply.Settled = true
		}
	}()
	if status != 0 {
		reply.Failure = &editorCaptureDiagnostic{Stage: "dump", ExitCode: &status}
		return
	}
	stage = "read"
	// HDC's shell text channel can retain a `cat` child after the remote file
	// has reached EOF, which fences every later editor read. Use HDC's bounded
	// file transport for the completed shell-owned file instead.
	layout, err := p.readEditorLayoutFile(ctx, r.BaseDevice, remote+"/layout.json")
	if err != nil {
		return
	}
	size := int64(len(layout))
	var windows []json.RawMessage
	if size < 2 || json.Unmarshal(layout, &windows) != nil || windows == nil {
		stage = "parse"
		reply.Failure = &editorCaptureDiagnostic{Stage: stage, Bytes: &size}
		return
	}
	reply.Layout = layout
	return
}

func (p *Provider) readEditorLayoutFile(ctx context.Context, d contracts.Device, remote string) ([]byte, error) {
	local, err := os.CreateTemp("", "vilox-harmony-editor-layout-*")
	if err != nil {
		return nil, err
	}
	path := local.Name()
	if err = local.Close(); err == nil {
		_, err = providers.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    []string{"-t", d.DebugTarget, "file", "recv", remote, path},
			Timeout: time.Until(deadlineOf(ctx)),
		})
	}
	defer os.Remove(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 2 || info.Size() > editorLayoutLimit {
		return nil, errors.New("HARMONY_EDITOR_LAYOUT_FILE_INVALID")
	}
	return os.ReadFile(path)
}
func persistEditorJob(path string, raw []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
func deadlineOf(ctx context.Context) time.Time { deadline, _ := ctx.Deadline(); return deadline }
func (p *Provider) editorJobExit(ctx context.Context, r contracts.PreparationRecord, job editorCaptureJob) (int, error) {
	raw, err := p.installationShell(ctx, r.BaseDevice, "cat "+word(editorJobRoot(job)+"/done")+" 2>&1")
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(raw))
	value, err := strconv.Atoi(text)
	if err != nil || value < 0 || value > 255 || strconv.Itoa(value) != text {
		return 0, errors.New("HARMONY_EDITOR_EXIT_INVALID")
	}
	return value, nil
}
func (p *Provider) settleEditorJob(ctx context.Context, r contracts.PreparationRecord, job editorCaptureJob, local string) error {
	if job.ExitCode == nil {
		status, err := p.editorJobExit(ctx, r, job)
		if err != nil {
			return err
		}
		job.ExitCode = &status
	}
	if err := writeRunnerReceipt(local, job); err != nil {
		return err
	}
	remote := word(editorJobRoot(job))
	script := "set -eu\nif [ -e " + remote + " ] || [ -L " + remote + " ]; then\nrm -r " + remote + "\nfi\n"
	_, err := p.installationShell(ctx, r.BaseDevice, script)
	if err != nil {
		return err
	}
	return os.Remove(local)
}
func (p *Provider) closeEditorService(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	p.editorMu.Lock()
	service := p.editorServices[r.PreparationID]
	p.editorMu.Unlock()
	if service != nil {
		service.mu.Lock()
		service.stopping = true
		service.mu.Unlock()
		service.cancel()
		if err := service.server.Shutdown(ctx); err != nil {
			return "", err
		}
		service.calls.Wait()
		select {
		case <-service.done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	p.editorMu.Lock()
	delete(p.editorServices, r.PreparationID)
	p.editorMu.Unlock()
	return "owned-editor-host-drained:" + r.PreparationID, nil
}

func (p *Provider) closeEditorJobs(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	// The editor service and its jobs belong to the prepared hardware before
	// the Runner connects; there may never have been a native session.
	if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
		return "", err
	}
	p.editorMu.Lock()
	active := p.editorServices[r.PreparationID]
	p.editorMu.Unlock()
	if active != nil {
		return "", errors.New("HARMONY_EDITOR_HOST_STILL_ACTIVE")
	}
	transportRecord := r
	transportRecord.BaseDevice = carrier
	entries, err := os.ReadDir(editorJobsDir(p, r))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || len(name) != 37 || !strings.HasSuffix(name, ".json") {
			return "", errors.New("HARMONY_EDITOR_JOB_INVALID")
		}
		raw, err := os.ReadFile(filepath.Join(editorJobsDir(p, r), name))
		if err != nil {
			return "", err
		}
		var job editorCaptureJob
		if json.Unmarshal(raw, &job) != nil || job.SourceHash != providers.BindingString(r, "harmonyEditorSourceHash") || job.Nonce+".json" != name || len(job.Nonce) != 32 || strings.ContainsAny(job.Nonce, "/\\") {
			return "", errors.New("HARMONY_EDITOR_JOB_OWNER_MISMATCH")
		}
		if _, err := hex.DecodeString(job.Nonce); err != nil {
			return "", err
		}
		if job.ExitCode != nil && (*job.ExitCode < 0 || *job.ExitCode > 255) {
			return "", errors.New("HARMONY_EDITOR_EXIT_INVALID")
		}
		if job.ExitCode == nil {
			status, err := p.editorJobExit(ctx, transportRecord, job)
			if err != nil {
				return "", err
			}
			job.ExitCode = &status
		}
		if err := p.settleEditorJob(ctx, transportRecord, job, filepath.Join(editorJobsDir(p, r), name)); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("owned-editor-jobs-drained:%s", r.PreparationID), nil
}

// The installed executor/controller stays unchanged. Reattach restores only
// this preparation's host read listener and its originally declared carrier.
func (p *Provider) reattachEditorService(ctx context.Context, r contracts.PreparationRecord) error {
	owned := false
	for _, resource := range r.Resources {
		if resource.Kind != "harmony_editor_service" {
			continue
		}
		if owned || resource.ResourceID != r.PreparationID+":harmony_editor_service" || resource.Status == "closed" {
			return errors.New("HARMONY_EDITOR_SERVICE_OWNER_MISMATCH")
		}
		owned = true
	}
	if !owned {
		return errors.New("HARMONY_EDITOR_SERVICE_BINDING_REQUIRED")
	}
	p.editorMu.Lock()
	existing := p.editorServices[r.PreparationID]
	p.editorMu.Unlock()
	if existing == nil {
		if err := p.startEditorService(r); err != nil {
			return err
		}
	}
	return p.ensureEditorForward(ctx, r)
}
