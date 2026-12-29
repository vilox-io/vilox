package workersup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox-device/processgroup"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type ManifestTest struct {
	VisualChecks []contracts.CaseVisualCheck `json:"visualChecks,omitempty"`
	TestID       string                      `json:"testId"`
	Title        string                      `json:"title"`
	File         string                      `json:"file"`
	Options      struct {
		AppID        string            `json:"appId,omitempty"`
		ID           string            `json:"id,omitempty"`
		Requires     map[string]any    `json:"requires"`
		Reset        map[string]string `json:"reset"`
		Platforms    []string          `json:"platforms"`
		RuntimeKinds []string          `json:"runtimeKinds"`
		Network      struct {
			ProxyOptional bool                          `json:"proxyOptional,omitempty"`
			Scope         string                        `json:"scope"`
			Vars          map[string]any                `json:"vars"`
			Environment   *contracts.NetworkEnvironment `json:"environment,omitempty"`
		} `json:"network"`
		TimeoutMs int `json:"timeoutMs"`
	} `json:"options"`
}
type Snapshot struct {
	Manifest     []ManifestTest                    `json:"manifest"`
	Config       map[string]any                    `json:"config"`
	InputRefs    []string                          `json:"inputRefs,omitempty"`
	ReplayInputs map[string]contracts.ReplayInputs `json:"replayInputs,omitempty"`
}
type Definition struct {
	SnapshotPath string
	Manifest     []ManifestTest
	Config       map[string]any
	InputRefs    []string
	ReplayInputs map[string]contracts.ReplayInputs
	Env          map[string]string
	EnvHash      string
}

func (snap Snapshot) definition(path string, env map[string]string) Definition {
	return Definition{
		SnapshotPath: path, Manifest: snap.Manifest, Config: snap.Config,
		InputRefs: snap.InputRefs, ReplayInputs: snap.ReplayInputs,
		Env: copyEnvironment(env), EnvHash: HashEnvironment(env),
	}
}

type Supervisor struct {
	Store      *store.Store
	Node       string
	Bootstrap  string
	Socket     string
	closed     bool
	deviceMu   sync.Mutex
	deviceLane map[string]chan struct{}
}

// Collection errors are an explicit protocol allowlist, never arbitrary author
// exceptions or stderr. The API can present the same fixed public explanation.
type CollectionError struct {
	code  string
	cause error
}

func (e *CollectionError) Unwrap() error { return e.cause }

func (e *CollectionError) Error() string { return e.code }
func (e *CollectionError) PublicMessage() string {
	switch e.code {
	case "MOCK_SCOPE_MISSING":
		return e.withAuthorDetail("用例引用了不存在的 Mock scope；请核对用例与项目配置中的名称。")
	case "UNSCOPED_MOCK_RULES_UNSUPPORTED":
		return "Mock 规则必须放在具名 scope 中；项目配置和 MockSet 不支持顶层 rules。"
	case "INVALID_MOCK_SCOPES":
		return "Mock scopes 必须是具名规则数组组成的对象，规则必须是对象。"
	case "INVALID_MOCK_CONFIG":
		return "项目和请求配置必须是对象。"
	case "INVALID_MOCKSET":
		return "MockSet 的根节点必须是对象。"
	case "UNSAFE_JSON_INTEGER":
		return "作者配置包含 JavaScript 无法安全表示的数值，未生成定义；请保留字段的原始类型。ProtoJSON int64／uint64 按协议使用十进制字符串。"
	case "INVALID_PROJECT_CONFIG":
		return "工作区配置无效；请核对 vilox.config.ts 中的 app 声明。"
	case "WEBVIEW_PORT_INVALID":
		return "鸿蒙 WebView 调试端口必须是 1025–65535 之间的整数。"
	}
	return "Collection failed."
}

func (e *CollectionError) withAuthorDetail(message string) string {
	var author *AuthorError
	if errors.As(e.cause, &author) {
		if detail, ok := strings.CutPrefix(author.Message, e.code+": "); ok && detail != "" {
			return message + " " + detail
		}
	}
	return message
}

func collectionFailure(result map[string]any) error {
	code, _ := result["error"].(string)
	switch code {
	case "MOCK_SCOPE_MISSING", "UNSCOPED_MOCK_RULES_UNSUPPORTED", "INVALID_MOCK_SCOPES", "INVALID_MOCK_CONFIG", "INVALID_MOCKSET", "UNSAFE_JSON_INTEGER", "INVALID_PROJECT_CONFIG", "WEBVIEW_PORT_INVALID":
		author, err := authorEnvelope(result, "collect")
		if err != nil {
			return err
		}
		failure := &CollectionError{code: code}
		if author != nil {
			failure.cause = author
		}
		return failure
	}
	return nil
}

func (s *Supervisor) Collect(ctx context.Context, root string, entries []string, config map[string]any, env map[string]string) (Definition, error) {
	request := map[string]any{"root": root, "entryPoints": entries}
	if config != nil {
		request["config"] = config
	}
	return s.collect(ctx, root, request, env)
}

// InspectReplay reads a publication source without executing the case.
func (s *Supervisor) InspectReplay(ctx context.Context, file string, source []byte) (contracts.ReplayInputs, error) {
	node, bootstrap, err := s.runtimePaths()
	if err != nil {
		return contracts.ReplayInputs{}, err
	}
	command := exec.CommandContext(ctx, node, filepath.Join(filepath.Dir(bootstrap), "replay-inputs.js"), file)
	command.Stdin = bytes.NewReader(source)
	command.Env = workerEnvironmentWithValues(nil, nil)
	output, err := command.Output()
	if err != nil {
		return contracts.ReplayInputs{}, err
	}
	var inputs contracts.ReplayInputs
	err = json.Unmarshal(output, &inputs)
	return inputs, err
}

// ProjectWebviewPort evaluates only the workspace configuration and returns
// its declared Harmony WebView debug port (0 when no port is declared).
func (s *Supervisor) ProjectWebviewPort(ctx context.Context, root, app string, workspaceSnapshot any, env map[string]string) (int, error) {
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("collect"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	request := map[string]any{"root": root, "app": app, "workspaceSnapshot": workspaceSnapshot}
	body, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	input := filepath.Join(dir, "input.json")
	if err := os.WriteFile(input, body, 0600); err != nil {
		return 0, err
	}
	result, err := s.execute(ctx, []string{"project-config", input, filepath.Join(dir, "config")}, environmentList(env), 2*time.Minute)
	if err != nil {
		return 0, err
	}
	raw, exists := result["webviewPort"]
	if !exists {
		return 0, errors.New("WEBVIEW_PORT_INVALID")
	}
	port, ok := contracts.JSONInteger(raw)
	if !ok || port != 0 && (port < 1025 || port > 65535) {
		return 0, errors.New("WEBVIEW_PORT_INVALID")
	}
	return int(port), nil
}

func (s *Supervisor) CollectSource(ctx context.Context, root, source string, config map[string]any, env map[string]string) (Definition, error) {
	request := map[string]any{"root": root, "entryPoints": []string{}, "source": source}
	if config != nil {
		request["config"] = config
	}
	return s.collect(ctx, root, request, env)
}

func (s *Supervisor) collect(ctx context.Context, root string, request map[string]any, env map[string]string) (definition Definition, err error) {
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("collect"))
	if e := os.MkdirAll(dir, 0700); e != nil {
		return Definition{}, e
	}
	// A failed collection produces no definition for anyone to release, so the
	// directory it created is removed here. Successful definitions keep it
	// until ReleaseDefinition.
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	input := filepath.Join(dir, "input.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	body, e := json.Marshal(request)
	if e != nil {
		return Definition{}, e
	}
	if e = os.WriteFile(input, body, 0600); e != nil {
		return Definition{}, e
	}
	_, e = s.execute(ctx, []string{"collect", input, snapshot}, environmentList(env), 2*time.Minute)
	if e != nil {
		return Definition{}, e
	}
	raw, e := os.ReadFile(snapshot)
	if e != nil {
		return Definition{}, e
	}
	var snap Snapshot
	if e = json.Unmarshal(raw, &snap); e != nil {
		return Definition{}, e
	}
	return snap.definition(snapshot, env), nil
}

// AdoptSnapshot copies an archived snapshot into supervisor ownership and
// parses it into a definition with the same lifecycle a fresh collection
// produces. Reproduction executes the exact frozen bytecode rather than
// rebuilding the bundle from source: rebuilding would re-resolve imports and
// the project configuration against whatever exists at collect time, which is
// precisely the drift the archive exists to exclude.
func (s *Supervisor) AdoptSnapshot(snapshotPath string, env map[string]string) (Definition, error) {
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return Definition{}, err
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Definition{}, err
	}
	if len(snap.Manifest) == 0 {
		return Definition{}, errors.New("DEFINITION_MISMATCH")
	}
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("collect"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Definition{}, err
	}
	snapshot := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(snapshot, raw, 0600); err != nil {
		_ = os.RemoveAll(dir)
		return Definition{}, err
	}
	return snap.definition(snapshot, env), nil
}

// ReleaseDefinition removes the collection snapshot behind d. The caller that
// requested the definition owns that snapshot until the last attempt using it
// has finished; export and import read run files, not this snapshot.
func (s *Supervisor) ReleaseDefinition(d Definition) {
	if d.SnapshotPath == "" {
		return
	}
	_ = os.RemoveAll(filepath.Dir(d.SnapshotPath))
}

// CleanupTemporary removes worker-owned staging directories left by a previous
// Engine process. Run archives live below each workspace's runs directory and
// are deliberately outside this cleanup scope.
func (s *Supervisor) CleanupTemporary() error {
	if err := removeTemporaryEntries(filepath.Join(s.Store.Root, "jobs"), "collect_"); err != nil {
		return err
	}
	return removeTemporaryEntries(filepath.Join(s.Store.Root, "attempt-workers"), "attempt_")
}

func removeTemporaryEntries(parent, prefix string) error {
	entries, err := os.ReadDir(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (s *Supervisor) ExecuteAttempt(ctx context.Context, d Definition, workspaceID, workspaceRoot, testID, attemptID, deviceID, platform, runtimeKind, appID string, timeout time.Duration) (map[string]any, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, errors.New("ATTEMPT_DEVICE_ID_REQUIRED")
	}
	raw, e := os.ReadFile(d.SnapshotPath)
	if e != nil {
		return nil, e
	}
	if platform != "android" && platform != "ios" && platform != "harmony" {
		return nil, errors.New("ATTEMPT_DEVICE_PLATFORM_REQUIRED")
	}
	if strings.TrimSpace(appID) == "" {
		return nil, errors.New("ATTEMPT_APP_ID_REQUIRED")
	}
	dir := filepath.Join(s.Store.Root, "attempt-workers", attemptID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	defer func() { _ = os.RemoveAll(dir) }()
	snapshot := filepath.Join(dir, "snapshot.json")
	if e = os.WriteFile(snapshot, raw, 0400); e != nil {
		return nil, e
	}
	var expected ManifestTest
	for _, test := range d.Manifest {
		if test.TestID == testID {
			expected = test
			break
		}
	}
	if expected.TestID == "" {
		return nil, errors.New("DEFINITION_MISMATCH")
	}
	result, err := s.executeLane(ctx, d, snapshot, workspaceRoot, testID, attemptID, deviceID, platform, runtimeKind, workspaceID, appID, timeout)
	if err != nil {
		return result, err
	}
	return result, validateAttemptOutcome(result, expected)
}

func (s *Supervisor) execute(ctx context.Context, args, env []string, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	node, bootstrap, err := s.runtimePaths()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, node, append([]string{bootstrap}, args...)...)
	cmd.Dir = filepath.Dir(bootstrap)
	cmd.Env = workerEnvironmentWithValues(environmentMap(env), []string{"VILOX_WORKER_IPC=1"})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = workerWaitDelay
	// A descendant may inherit stdout after the parent exits. Own the pipe so
	// Wait(parent) can return before group retirement; exec's internal copying
	// pipe would otherwise block Wait on that descendant. Stderr's nil setting
	// connects directly to /dev/null, without another copying pipe.
	output, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	defer writer.Close()
	resultReader, resultWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer resultReader.Close()
	defer resultWriter.Close()
	control, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer control.Close()
	cmd.ExtraFiles = []*os.File{control, resultWriter}
	cmd.Stdout = writer
	var result map[string]any
	var resultErr error
	resultDone := make(chan error, 1)

	startErr := cmd.Start()
	e := startErr
	if startErr == nil {
		_ = writer.Close()
		_ = resultWriter.Close()
		go func() {
			result, resultErr = readWorkerFrame(resultReader)
			extra, err := io.Copy(io.Discard, resultReader)
			if extra != 0 {
				resultErr = errors.New("WORKER_INVALID_RESULT")
			}
			resultDone <- errors.Join(resultErr, err)
		}()
		copied := make(chan error, 1)
		go func() { _, err := io.Copy(io.Discard, output); copied <- err }()
		e = errors.Join(e, cmd.Wait())
		e = errors.Join(e, drainWorkerOutput(output, copied))
		e = errors.Join(e, drainWorkerOutput(resultReader, resultDone))
	}
	if e != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result, ErrWorkerTimedOut
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return result, context.Canceled
		}
		if len(args) > 0 && (args[0] == "collect" || args[0] == "project-config") {
			if failure := collectionFailure(result); failure != nil {
				return result, failure
			}
			author, envelopeErr := authorEnvelope(result, "collect")
			if envelopeErr != nil {
				return result, envelopeErr
			}
			if author != nil && author.Phase == "collect" {
				return result, author
			}
		}
		return result, fmt.Errorf("WORKER_EXECUTION_FAILED: %T", e)
	}
	if result == nil {
		return nil, errors.New("WORKER_INVALID_RESULT")
	}
	return result, nil
}
