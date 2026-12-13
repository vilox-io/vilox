package harmony

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/proxyroute"
)

const editorLayoutLimit = 8 << 20
const (
	editorDevicePortFirst = 41000
	editorDevicePortLast  = 50999
)

type harmonyBootstrap struct {
	providers.NativeBootstrap
	EditorPort int `json:"editorPort"`
}
type editorCaptureService struct {
	server *http.Server
	lane   sync.Mutex
	route  editorCarrier
	target string
}
type editorCaptureRequest struct {
	PreparationID string  `json:"preparationId"`
	DeviceID      string  `json:"deviceId"`
	RemainingMs   int64   `json:"remainingMs"`
	Text          *string `json:"text,omitempty"`
}
type editorCaptureDiagnostic struct {
	Stage    string `json:"stage"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Bytes    *int64 `json:"bytes,omitempty"`
}
type editorCaptureReply struct {
	PreparationID string                   `json:"preparationId"`
	DeviceID      string                   `json:"deviceId"`
	Settled       bool                     `json:"settled"`
	Layout        json.RawMessage          `json:"editorLayout,omitempty"`
	Failure       *editorCaptureDiagnostic `json:"editorFailure,omitempty"`
}
type editorCaptureJob struct {
	PreparationID string `json:"preparationId"`
	DeviceID      string `json:"deviceId"`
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
	if !uiTestPreparationID.MatchString(r.PreparationID) || host < 1024 || host > 65535 || remote < editorDevicePortFirst || remote > editorDevicePortLast {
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
	if err := p.clearEditorForwards(ctx, r); err != nil {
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
	value := harmonyBootstrap{NativeBootstrap: bootstrap, EditorPort: devicePort}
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
	return map[string]any{"harmonyEditorHostPort": host, "harmonyEditorDevicePort": devicePort}, nil
}

func (p *Provider) clearEditorForwards(ctx context.Context, r contracts.PreparationRecord) error {
	rows, err := p.proxyInventory(ctx, r.BaseDevice.DebugTarget)
	if err != nil {
		return err
	}
	for _, row := range rows {
		port, ok := strings.CutPrefix(row.First, "tcp:")
		if !ok || row.Target != r.BaseDevice.DebugTarget || row.Direction != "reverse" {
			continue
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < editorDevicePortFirst || number > editorDevicePortLast {
			continue
		}
		if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "fport", "rm", row.First, row.Second}, Timeout: 10 * time.Second}); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) startEditorService(r contracts.PreparationRecord) error {
	route, err := p.editorForward(r)
	if err != nil {
		return err
	}
	service := &editorCaptureService{route: route, target: r.BaseDevice.DebugTarget}
	service.server = &http.Server{ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { p.serveEditorCapture(service, r, w, request) })}
	p.editorMu.Lock()
	if p.editorServices == nil {
		p.editorServices = map[string]*editorCaptureService{}
	}
	if previous, exists := p.editorServices[r.DeviceID]; exists {
		delete(p.editorServices, r.DeviceID)
		p.editorMu.Unlock()
		p.stopEditorService(context.Background(), previous)
		p.editorMu.Lock()
	}
	listener, err := net.Listen("tcp4", route.hostAddress)
	if err != nil {
		if current, owned := p.editorServices[r.DeviceID]; owned && current == service {
			delete(p.editorServices, r.DeviceID)
		}
		p.editorMu.Unlock()
		return err
	}
	p.editorServices[r.DeviceID] = service
	p.editorMu.Unlock()
	go func() { _ = service.server.Serve(listener) }()
	return nil
}

// stopEditorService closes the host listener and removes the exact reverse
// mapping this service created. It runs outside editorMu: both operations wait
// on the device or on in-flight requests and must not serialize unrelated ones.
func (p *Provider) stopEditorService(ctx context.Context, service *editorCaptureService) {
	_ = service.server.Close()
	if service.target != "" {
		stop, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, _ = providers.Run(stop, providers.Command{Tool: p.Tool, Args: []string{"-t", service.target, "fport", "rm", service.route.deviceNode, service.route.hostNode}, Timeout: 10 * time.Second})
	}
}

func (p *Provider) Close(ctx context.Context) error {
	p.editorMu.Lock()
	services := p.editorServices
	p.editorServices = nil
	p.editorMu.Unlock()
	for _, service := range services {
		p.stopEditorService(ctx, service)
	}
	_ = p.PlatformProvider.ReleaseHarmonyForwards(ctx)
	return nil
}

func (p *Provider) serveEditorCapture(service *editorCaptureService, r contracts.PreparationRecord, w http.ResponseWriter, request *http.Request) {
	editorRoute := "/" + r.PreparationID + "/editor-"
	input := request.URL.Path == editorRoute+"text"
	if request.Method != http.MethodPost || (!input && request.URL.Path != editorRoute+"layout") || request.URL.RawQuery != "" {
		http.NotFound(w, request)
		return
	}
	var in editorCaptureRequest
	readLimit := int64(4096)
	if input {
		readLimit += 6 * 16384
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, request.Body, readLimit))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.PreparationID != r.PreparationID || in.DeviceID != r.DeviceID ||
		in.RemainingMs < 1 || in.RemainingMs > 2147483647 || (in.Text != nil) != input ||
		(input && (*in.Text == "" || strings.ContainsRune(*in.Text, 0) || utf8.RuneCountInString(*in.Text) > 16384)) {
		http.Error(w, "invalid editor request", http.StatusBadRequest)
		return
	}
	// The App's one SDK lane dispatches a single read. Reject overlap rather than
	// queueing it beyond its owning operation deadline.
	if !service.lane.TryLock() {
		http.Error(w, "editor source busy", http.StatusConflict)
		return
	}
	defer service.lane.Unlock()
	ctx, cancel := context.WithTimeout(request.Context(), time.Duration(in.RemainingMs)*time.Millisecond)
	defer cancel()
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	var result editorCaptureReply
	if input {
		result = p.typeEditorText(ctx, r, *in.Text)
	} else {
		result = p.captureEditorLayout(ctx, r)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}

func (p *Provider) typeEditorText(ctx context.Context, r contracts.PreparationRecord, text string) editorCaptureReply {
	reply := editorCaptureReply{PreparationID: r.PreparationID, DeviceID: r.DeviceID}
	output, err := p.runShellScript(ctx, r.BaseDevice, "/system/bin/uitest uiInput text "+word(text))
	switch {
	case err != nil:
		reply.Failure = &editorCaptureDiagnostic{Stage: "input"}
	case strings.TrimSpace(string(output)) != "No Error":
		reply.Settled = true
		reply.Failure = &editorCaptureDiagnostic{Stage: "input"}
	default:
		reply.Settled = true
	}
	return reply
}
func (p *Provider) captureEditorLayout(ctx context.Context, r contracts.PreparationRecord) (reply editorCaptureReply) {
	reply = editorCaptureReply{PreparationID: r.PreparationID, DeviceID: r.DeviceID}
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
	job := editorCaptureJob{PreparationID: r.PreparationID, DeviceID: r.DeviceID, Nonce: hex.EncodeToString(nonce)}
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
	// Once the CLI exit is captured the shell is strict again: a failed or
	// truncated done write, or a readback that cannot print the file, exits
	// nonzero before the status text reaches stdout. The status therefore
	// arrives in this one shell session instead of a second HDC round trip.
	script := "set -eu\numask 077\nmkdir " + word(remote) + "\nset +e\n/system/bin/uitest dumpLayout -i -p " + word(remote+"/layout.json") + " >/dev/null 2>/dev/null\ncode=$?\nset -e\nprintf '%s\\n' \"$code\" > " + word(remote+"/done") + "\ncat " + word(remote+"/done") + "\n"
	stage = "dump"
	release, err := p.acquireLayoutDump(ctx, r.BaseDevice)
	if err != nil {
		// No remote job was dispatched while waiting for the dump slot.
		reply.Settled = true
		if err := os.Remove(local); err != nil {
			stage = "remove"
		}
		return
	}
	output, err := p.runShellScript(ctx, r.BaseDevice, script)
	release()
	if err != nil {
		return
	}
	stage = "exit"
	status, err := parseEditorJobExit(output)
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
	// has reached EOF, which blocks every later editor read. Use HDC's bounded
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
	deadline, _ := ctx.Deadline()
	if err = local.Close(); err == nil {
		_, err = providers.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    []string{"-t", d.DebugTarget, "file", "recv", remote, path},
			Timeout: time.Until(deadline),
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
func (p *Provider) editorJobExit(ctx context.Context, r contracts.PreparationRecord, job editorCaptureJob) (int, error) {
	raw, err := p.runShellScript(ctx, r.BaseDevice, "cat "+word(editorJobRoot(job)+"/done")+" 2>&1")
	if err != nil {
		return 0, err
	}
	return parseEditorJobExit(raw)
}
func parseEditorJobExit(raw []byte) (int, error) {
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
	_, err := p.runShellScript(ctx, r.BaseDevice, script)
	if err != nil {
		return err
	}
	return os.Remove(local)
}
