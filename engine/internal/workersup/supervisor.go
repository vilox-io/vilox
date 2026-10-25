package workersup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type ManifestTest struct {
	TestID   string `json:"testId"`
	Title    string `json:"title"`
	File     string `json:"file"`
	LineHash string `json:"lineHash"`
	Hash     string `json:"hash"`
	Options  struct {
		Requires     map[string]json.RawMessage `json:"requires"`
		Reset        map[string]string          `json:"reset"`
		Platforms    []string                   `json:"platforms"`
		RuntimeKinds []string                   `json:"runtimeKinds"`
		Network      struct {
			Scope string         `json:"scope"`
			Vars  map[string]any `json:"vars"`
		} `json:"network"`
		Recovery struct {
			Max       int    `json:"max"`
			Baseline  string `json:"baseline"`
			TimeoutMs int    `json:"timeoutMs"`
		} `json:"recovery"`
		Retry     int `json:"retry"`
		TimeoutMs int `json:"timeoutMs"`
	} `json:"options"`
	Row map[string]string `json:"row"`
}
type Snapshot struct {
	Version         string         `json:"version"`
	ProtocolVersion string         `json:"protocolVersion"`
	Bundle          string         `json:"bundle"`
	BundleHash      string         `json:"bundleHash"`
	Manifest        []ManifestTest `json:"manifest"`
	Assets          map[string]struct {
		Path   string `json:"path"`
		Hash   string `json:"hash"`
		Base64 string `json:"base64"`
	} `json:"assets"`
	Config        map[string]any    `json:"config"`
	SourceGraph   map[string]string `json:"sourceGraph"`
	FlowSelectors json.RawMessage   `json:"flowSelectors"`
	Hash          string            `json:"hash"`
}
type Definition struct {
	DefinitionHash string         `json:"definitionHash"`
	SnapshotHash   string         `json:"snapshotHash"`
	WorkspaceID    string         `json:"workspaceId"`
	SnapshotPath   string         `json:"snapshotPath"`
	Manifest       []ManifestTest `json:"manifest"`
	Config         map[string]any `json:"config"`
	CreatedAt      string         `json:"createdAt"`
}
type Supervisor struct {
	Store     *store.Store
	Node      string
	Bootstrap string
	Socket    string
	admission workerAdmission
	recovery  workerRecovery
}

// Collection errors are an explicit protocol allowlist, never arbitrary author
// exceptions or stderr. The API can present the same fixed public explanation.
type CollectionError struct{ code string }

func (e *CollectionError) Error() string { return e.code }
func (e *CollectionError) PublicMessage() string {
	switch e.code {
	case "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS":
		return "动态资产引用需要在 vilox.config.ts 的 assets 数组中显式列出完整文件集合。"
	case "INVALID_EXPLICIT_ASSET_CLOSURE":
		return "assets 必须是工作区内文件路径组成的数组。"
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
	}
	return "Collection failed."
}

func collectionFailure(result map[string]any) error {
	code, _ := result["error"].(string)
	switch code {
	case "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS", "INVALID_EXPLICIT_ASSET_CLOSURE", "UNSCOPED_MOCK_RULES_UNSUPPORTED", "INVALID_MOCK_SCOPES", "INVALID_MOCK_CONFIG", "INVALID_MOCKSET", "UNSAFE_JSON_INTEGER":
		return &CollectionError{code: code}
	}
	return nil
}

func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (s *Supervisor) Collect(ctx context.Context, workspace, root string, entries []string, config map[string]any, flow string, inputs map[string]string) (Definition, error) {
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("collect"))
	if e := os.MkdirAll(dir, 0700); e != nil {
		return Definition{}, e
	}
	input := filepath.Join(dir, "input.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	request := map[string]any{"root": root, "entryPoints": entries, "flowSource": flow, "flowInputs": inputs}
	if config != nil {
		request["config"] = config
	}
	body, e := json.Marshal(request)
	if e != nil {
		return Definition{}, e
	}
	if e = os.WriteFile(input, body, 0600); e != nil {
		return Definition{}, e
	}
	_, e = s.execute(ctx, []string{"collect", input, snapshot}, nil, 2*time.Minute)
	if e != nil {
		return Definition{}, e
	}
	raw, e := os.ReadFile(snapshot)
	if e != nil {
		return Definition{}, e
	}
	snap, e := VerifySnapshot(raw)
	if e != nil {
		return Definition{}, e
	}
	if e = validateFlowSelectors(snap, flow); e != nil {
		return Definition{}, e
	}
	artifacts, e := s.freezeArtifacts(ctx, root, snap.Config)
	if e != nil {
		return Definition{}, e
	}
	snap.Config["frozenInstallArtifacts"] = artifacts
	defHash := DefinitionIdentity(workspace, Hash(raw), artifacts)
	frozenDir := filepath.Join(s.Store.Root, "definitions", defHash)
	if e = os.MkdirAll(frozenDir, 0700); e != nil {
		return Definition{}, e
	}
	frozenPath := filepath.Join(frozenDir, "snapshot.json")
	if e = publishSnapshot(frozenPath, raw); e != nil {
		return Definition{}, e
	}
	d := Definition{DefinitionHash: defHash, SnapshotHash: Hash(raw), WorkspaceID: workspace, SnapshotPath: frozenPath, Manifest: snap.Manifest, Config: snap.Config, CreatedAt: store.Now()}
	var existing Definition
	if _, e = s.Store.Get(ctx, "definition", defHash, &existing); e == nil {
		if existing.WorkspaceID != workspace || existing.SnapshotHash != d.SnapshotHash || existing.SnapshotPath != frozenPath {
			return Definition{}, errors.New("IMMUTABLE_DEFINITION_CONFLICT")
		}
		return existing, nil
	} else if !errors.Is(e, store.ErrNotFound) {
		return Definition{}, e
	}
	e = s.Store.Batch(ctx, []store.Doc{{Kind: "definition", ID: defHash, Workspace: workspace, Value: d, CreateOnly: true}}, "definition.frozen", defHash, nil)
	if errors.Is(e, store.ErrConflict) {
		if _, readErr := s.Store.Get(ctx, "definition", defHash, &existing); readErr == nil && existing.WorkspaceID == workspace && existing.SnapshotHash == d.SnapshotHash && existing.SnapshotPath == frozenPath {
			return existing, nil
		}
	}
	return d, e
}

// Publish complete bytes once. Recollection reads an existing immutable file;
// it never reopens a read-only snapshot for writing or overwrites another job.
func publishSnapshot(path string, raw []byte) error {
	if old, err := os.ReadFile(path); err == nil {
		if !bytes.Equal(old, raw) {
			return errors.New("IMMUTABLE_DEFINITION_CONFLICT")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".snapshot-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0400); err == nil {
		_, err = tmp.Write(raw)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(tmp.Name(), path); err != nil {
		if !os.IsExist(err) {
			return err
		}
		old, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !bytes.Equal(old, raw) {
			return errors.New("IMMUTABLE_DEFINITION_CONFLICT")
		}
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
func VerifySnapshot(raw []byte) (Snapshot, error) {
	var s Snapshot
	if len(raw) > 64<<20 {
		return s, errors.New("snapshot too large")
	}
	if e := json.Unmarshal(raw, &s); e != nil {
		return s, e
	}
	needle := []byte(`,"hash":"` + s.Hash + `"}`)
	if !bytes.HasSuffix(raw, needle) {
		return s, errors.New("snapshot serialization mismatch")
	}
	prefix := append(append([]byte{}, raw[:len(raw)-len(needle)]...), '}')
	if Hash(prefix) != s.Hash {
		return s, errors.New("DEFINITION_MISMATCH")
	}
	if s.ProtocolVersion != contracts.ProtocolVersion {
		return s, errors.New("WORKER_PROTOCOL_MISMATCH")
	}
	if len(s.Manifest) == 0 {
		return s, errors.New("empty manifest")
	}
	return s, nil
}
func (s *Supervisor) ExecuteAttempt(ctx context.Context, d Definition, testID, attemptID, token string, timeout time.Duration) (map[string]any, error) {
	raw, e := os.ReadFile(d.SnapshotPath)
	if e != nil {
		return nil, e
	}
	if Hash(raw) != d.SnapshotHash {
		return nil, errors.New("DEFINITION_MISMATCH")
	}
	if _, e = VerifySnapshot(raw); e != nil {
		return nil, e
	}
	dir := filepath.Join(s.Store.Root, "attempt-workers", attemptID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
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
	result, err := s.executeOwned(ctx, attemptID, []string{"attempt", snapshot, testID}, []string{"VILOX_SOCKET=" + s.Socket, "VILOX_ATTEMPT_TOKEN=" + token, "VILOX_ATTEMPT_ID=" + attemptID, "VILOX_WORKSPACE=" + d.WorkspaceID}, timeout)
	if err != nil {
		return result, err
	}
	return result, validateAttemptOutcome(result, expected)
}

type limited struct{ bytes.Buffer }

func (b *limited) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len() < 1<<20 {
		left := (1 << 20) - b.Len()
		if left > n {
			left = n
		}
		b.Buffer.Write(p[:left])
	}
	return n, nil
}

func runtimeOverrideEnvironment(key string) bool {
	if strings.HasPrefix(key, "dyld_") || strings.HasPrefix(key, "esbuild_") {
		return true
	}
	switch key {
	case "node_options", "node_path", "node_icu_data", "node_extra_ca_certs", "node_compile_cache",
		"ld_preload", "ld_library_path", "ld_audit", "openssl_conf", "openssl_modules", "openssl_engines":
		return true
	}
	return false
}

// Keep author execution deterministic across entry points: inherited Node,
// compiler and loader overrides must not change which configured runtime runs.
// Ordinary inputs remain available; attempt-specific values come from Engine.
func workerEnvironment(explicit []string) []string {
	result := make([]string, 0, len(os.Environ())+len(explicit))
	for _, value := range os.Environ() {
		key := strings.ToLower(strings.SplitN(value, "=", 2)[0])
		if strings.HasPrefix(key, "vilox_") || key == "http_proxy" || key == "https_proxy" || key == "all_proxy" || key == "no_proxy" || runtimeOverrideEnvironment(key) {
			continue
		}
		result = append(result, value)
	}
	for _, value := range explicit {
		if !runtimeOverrideEnvironment(strings.ToLower(strings.SplitN(value, "=", 2)[0])) {
			result = append(result, value)
		}
	}
	return result
}

func (s *Supervisor) execute(ctx context.Context, args, env []string, timeout time.Duration) (map[string]any, error) {
	return s.executeOwned(ctx, "", args, env, timeout)
}
func (s *Supervisor) executeOwned(ctx context.Context, attemptID string, args, env []string, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.recovery.check(ctx, s.Store); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrWorkerTimedOut
		}
		return nil, err
	}
	release, err := s.admission.acquire(ctx, compilation(args))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrWorkerTimedOut
		}
		return nil, err
	}
	retired := true // No process exists until Start succeeds.
	defer func() {
		if retired {
			release()
		}
	}()
	// Resolve configured paths before changing the child's cwd. A relative
	// --worker or --node is relative to the Engine's startup directory.
	bootstrap, err := filepath.Abs(s.Bootstrap)
	if err != nil || s.Bootstrap == "" {
		return nil, errors.New("RUNTIME_BOOTSTRAP_UNAVAILABLE")
	}
	node, err := exec.LookPath(s.Node)
	if err == nil {
		node, err = filepath.Abs(node)
	}
	if err != nil {
		return nil, errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	cmd := exec.CommandContext(ctx, node, append([]string{bootstrap}, args...)...)
	cmd.Dir = filepath.Dir(bootstrap)
	cmd.Env = workerEnvironment(env)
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
	var stdout limited
	cmd.Stdout = writer
	var worker contracts.ResourceClosure
	workspace := ""
	if attemptID != "" {
		var attempt contracts.Attempt
		if _, err := s.Store.Get(ctx, "attempt", attemptID, &attempt); err != nil {
			return nil, err
		}
		var run contracts.Run
		if _, err := s.Store.Get(ctx, "run", attempt.RunID, &run); err != nil {
			return nil, err
		}
		workspace = run.WorkspaceID
		worker = contracts.ResourceClosure{ResourceID: attemptID + ":worker", Kind: "worker_process", OwnerScope: "attempt", OwnerID: attemptID, DeviceID: attempt.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
	} else if s.Store != nil {
		id := store.ID("worker")
		worker = contracts.ResourceClosure{ResourceID: id, Kind: "worker_process", OwnerScope: "studio", OwnerID: id, Critical: true, Status: "pending"}
	}
	if s.Store != nil {
		worker.Metadata = map[string]any{}
		if len(args) > 0 {
			worker.Metadata["operation"] = args[0]
		}
		if err := s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: worker.ResourceID, Workspace: workspace, Value: worker, CreateOnly: true}}, "worker.start_planned", attemptID, nil); err != nil {
			return nil, err
		}
	}
	startErr := cmd.Start()
	e := startErr
	var groupErr error
	if startErr == nil {
		retired = false
		_ = writer.Close()
		copied := make(chan error, 1)
		go func() { _, err := io.Copy(&stdout, output); copied <- err }()
		if s.Store != nil {
			worker.Metadata["processGroupId"] = cmd.Process.Pid
			// A failed source publication cannot leave the newly started group
			// running. Cancellation reaches the same group-close path as callers.
			e = s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: worker.ResourceID, Workspace: workspace, Value: worker}}, "worker.started", worker.OwnerID, nil)
			if e != nil {
				cancel()
			}
		}
		e = errors.Join(e, cmd.Wait())
		groupErr = processgroup.Retire(cmd.Process.Pid, cmd.ProcessState)
		if groupErr != nil {
			// Closing a local reader only joins our I/O goroutine. It is not
			// evidence that the original author group has stopped.
			_ = output.Close()
		}
		copyErr, drainErr := drainWorkerOutput(output, copied)
		e = errors.Join(e, copyErr)
		groupErr = errors.Join(groupErr, drainErr)
		e = errors.Join(e, groupErr)
		retired = groupErr == nil
	}
	if s.Store != nil {
		var retirementErr error
		worker, retirementErr = workerRetirementClosure(worker, startErr, cmd.ProcessState, groupErr)
		e = errors.Join(e, retirementErr)
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		writeErr := s.Store.Batch(persist, []store.Doc{{Kind: "closure", ID: worker.ResourceID, Workspace: workspace, Value: worker}}, "worker.retired", attemptID, nil)
		cancel()
		if writeErr != nil {
			retired = startErr != nil
			return nil, errors.Join(e, writeErr)
		}
	}
	lines := bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n"))
	var result map[string]any
	if len(lines) > 0 {
		json.Unmarshal(lines[len(lines)-1], &result)
	}
	if e != nil {
		if groupErr != nil {
			return result, &workerGroupError{cause: errors.Join(ErrWorkerGroupUnconfirmed, groupErr, ctx.Err())}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result, ErrWorkerTimedOut
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return result, context.Canceled
		}
		if len(args) > 0 && args[0] == "collect" {
			if failure := collectionFailure(result); failure != nil {
				return result, failure
			}
		}
		return result, fmt.Errorf("WORKER_EXECUTION_FAILED: %T", e)
	}
	if result == nil {
		return nil, errors.New("WORKER_INVALID_RESULT")
	}
	return result, nil
}

func workerRetirementClosure(worker contracts.ResourceClosure, startErr error, state *os.ProcessState, groupErr error) (contracts.ResourceClosure, error) {
	worker.Status, worker.ProofRef, worker.Reason = "closed", "worker-group-retired:"+worker.OwnerID, ""
	if startErr != nil {
		worker.ProofRef = "worker-not-started:" + worker.OwnerID
	} else if state == nil {
		worker.Status, worker.ProofRef, worker.Reason = "unresolved", "", "WORKER_WAIT_UNCONFIRMED"
		return worker, errors.New("WORKER_WAIT_UNCONFIRMED")
	} else if groupErr != nil {
		worker.Status, worker.ProofRef, worker.Reason = "unresolved", "", ErrWorkerGroupUnconfirmed.Error()
		if errors.Is(groupErr, ErrWorkerOutputUnconfirmed) {
			worker.Reason = ErrWorkerOutputUnconfirmed.Error()
		}
		return worker, errors.Join(ErrWorkerGroupUnconfirmed, groupErr)
	}
	return worker, nil
}
func (s *Supervisor) ExportFlow(ctx context.Context, source string, inputs map[string]string) (string, error) {
	if inputs == nil {
		inputs = map[string]string{}
	}
	dir, e := os.MkdirTemp(s.Store.Root, "flow-export-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "input.json")
	raw, e := json.Marshal(map[string]any{"source": source, "inputs": inputs})
	if e != nil {
		return "", e
	}
	if e = os.WriteFile(input, raw, 0600); e != nil {
		return "", e
	}
	result, e := s.execute(ctx, []string{"export-flow", input}, nil, 15*time.Second)
	if e != nil {
		return "", e
	}
	text, ok := result["source"].(string)
	if !ok {
		return "", errors.New("FLOW_EXPORT_INVALID")
	}
	return text, nil
}
