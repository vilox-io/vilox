package workersup

import (
	"bytes"
	"context"
	"crypto/sha256"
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

type RuntimeIdentity struct {
	NodeVersion     string `json:"nodeVersion"`
	BootstrapHash   string `json:"bootstrapHash"`
	SDKHash         string `json:"sdkHash"`
	ProtocolVersion string `json:"protocolVersion"`
}
type ManifestTest struct {
	TestID   string `json:"testId"`
	Title    string `json:"title"`
	File     string `json:"file"`
	LineHash string `json:"lineHash"`
	Hash     string `json:"hash"`
	Options  struct {
		Requires  map[string]json.RawMessage `json:"requires"`
		Reset     map[string]string          `json:"reset"`
		Platforms []string                   `json:"platforms"`
		Network   struct {
			Scope string         `json:"scope"`
			Vars  map[string]any `json:"vars"`
		} `json:"network"`
		Retry     int `json:"retry"`
		TimeoutMs int `json:"timeoutMs"`
	} `json:"options"`
	Row map[string]string `json:"row"`
}
type Snapshot struct {
	Version         string         `json:"version"`
	ProtocolVersion string         `json:"protocolVersion"`
	RuntimeHash     string         `json:"runtimeHash"`
	Bundle          string         `json:"bundle"`
	BundleHash      string         `json:"bundleHash"`
	Manifest        []ManifestTest `json:"manifest"`
	Assets          map[string]struct {
		Path   string `json:"path"`
		Hash   string `json:"hash"`
		Base64 string `json:"base64"`
	} `json:"assets"`
	Config      map[string]any    `json:"config"`
	SourceGraph map[string]string `json:"sourceGraph"`
	Hash        string            `json:"hash"`
}
type Definition struct {
	DefinitionHash string          `json:"definitionHash"`
	SnapshotHash   string          `json:"snapshotHash"`
	WorkspaceID    string          `json:"workspaceId"`
	SnapshotPath   string          `json:"snapshotPath"`
	Runtime        RuntimeIdentity `json:"runtime"`
	Manifest       []ManifestTest  `json:"manifest"`
	Config         map[string]any  `json:"config"`
	CreatedAt      string          `json:"createdAt"`
}
type Supervisor struct {
	Store     *store.Store
	Node      string
	Bootstrap string
	Socket    string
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
	}
	return "Collection failed."
}

func collectionFailure(result map[string]any) error {
	code, _ := result["error"].(string)
	switch code {
	case "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS", "INVALID_EXPLICIT_ASSET_CLOSURE":
		return &CollectionError{code: code}
	}
	return nil
}

func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (s *Supervisor) Identity(ctx context.Context) (RuntimeIdentity, error) {
	b, e := os.ReadFile(s.Bootstrap)
	if e != nil {
		return RuntimeIdentity{}, e
	}
	meta, e := os.ReadFile(filepath.Join(filepath.Dir(s.Bootstrap), "runtime.json"))
	if e != nil {
		return RuntimeIdentity{}, e
	}
	var m struct {
		SDKHash         string `json:"sdkHash"`
		ProtocolVersion string `json:"protocolVersion"`
	}
	if e = json.Unmarshal(meta, &m); e != nil {
		return RuntimeIdentity{}, e
	}
	actualSDK, e := os.ReadFile(filepath.Join(filepath.Dir(s.Bootstrap), "index.js"))
	if e != nil {
		return RuntimeIdentity{}, e
	}
	if Hash(actualSDK) != m.SDKHash {
		return RuntimeIdentity{}, errors.New("SDK_RUNTIME_HASH_MISMATCH")
	}
	v, e := exec.CommandContext(ctx, s.Node, "--version").Output()
	if e != nil {
		return RuntimeIdentity{}, errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	return RuntimeIdentity{NodeVersion: strings.TrimSpace(string(v)), BootstrapHash: Hash(b), SDKHash: m.SDKHash, ProtocolVersion: m.ProtocolVersion}, nil
}
func (s *Supervisor) Collect(ctx context.Context, workspace, root string, entries []string, config map[string]any, flow string, inputs map[string]string) (Definition, error) {
	identity, e := s.Identity(ctx)
	if e != nil {
		return Definition{}, e
	}
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("collect"))
	if e = os.MkdirAll(dir, 0700); e != nil {
		return Definition{}, e
	}
	input := filepath.Join(dir, "input.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	body, e := json.Marshal(map[string]any{"root": root, "entryPoints": entries, "config": config, "flowSource": flow, "flowInputs": inputs})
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
	if snap.RuntimeHash != identity.SDKHash || snap.ProtocolVersion != identity.ProtocolVersion {
		return Definition{}, errors.New("DEFINITION_RUNTIME_MISMATCH")
	}
	artifacts, e := s.freezeArtifacts(ctx, root, snap.Config)
	if e != nil {
		return Definition{}, e
	}
	snap.Config["frozenInstallArtifacts"] = artifacts
	defHash := DefinitionIdentity(workspace, Hash(raw), identity, artifacts)
	frozenDir := filepath.Join(s.Store.Root, "definitions", defHash)
	if e = os.MkdirAll(frozenDir, 0700); e != nil {
		return Definition{}, e
	}
	frozenPath := filepath.Join(frozenDir, "snapshot.json")
	if e = publishSnapshot(frozenPath, raw); e != nil {
		return Definition{}, e
	}
	d := Definition{DefinitionHash: defHash, SnapshotHash: Hash(raw), WorkspaceID: workspace, SnapshotPath: frozenPath, Runtime: identity, Manifest: snap.Manifest, Config: snap.Config, CreatedAt: store.Now()}
	var existing Definition
	if _, e = s.Store.Get(ctx, "definition", defHash, &existing); e == nil {
		if existing.WorkspaceID != workspace || existing.SnapshotHash != d.SnapshotHash || existing.Runtime != d.Runtime || existing.SnapshotPath != frozenPath {
			return Definition{}, errors.New("IMMUTABLE_DEFINITION_CONFLICT")
		}
		return existing, nil
	} else if !errors.Is(e, store.ErrNotFound) {
		return Definition{}, e
	}
	e = s.Store.Batch(ctx, []store.Doc{{Kind: "definition", ID: defHash, Workspace: workspace, Value: d, CreateOnly: true}}, "definition.frozen", defHash, nil)
	if errors.Is(e, store.ErrConflict) {
		if _, readErr := s.Store.Get(ctx, "definition", defHash, &existing); readErr == nil && existing.WorkspaceID == workspace && existing.SnapshotHash == d.SnapshotHash && existing.Runtime == d.Runtime && existing.SnapshotPath == frozenPath {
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
	if len(s.Manifest) == 0 {
		return s, errors.New("empty manifest")
	}
	return s, nil
}
func (s *Supervisor) ExecuteAttempt(ctx context.Context, d Definition, testID, attemptID, token string, timeout time.Duration) (map[string]any, error) {
	identity, e := s.Identity(ctx)
	if e != nil {
		return nil, e
	}
	if identity != d.Runtime {
		return nil, errors.New("DEFINITION_RUNTIME_MISMATCH")
	}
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
	result, err := s.execute(ctx, []string{"attempt", snapshot, testID}, []string{"VILOX_SOCKET=" + s.Socket, "VILOX_ATTEMPT_TOKEN=" + token, "VILOX_ATTEMPT_ID=" + attemptID, "VILOX_WORKSPACE=" + d.WorkspaceID}, timeout)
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
func (s *Supervisor) execute(ctx context.Context, args, env []string, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Node, append([]string{s.Bootstrap}, args...)...)
	cmd.Dir = filepath.Dir(s.Bootstrap)
	for _, v := range os.Environ() {
		k := strings.ToLower(strings.SplitN(v, "=", 2)[0])
		if strings.HasPrefix(k, "vilox_") || k == "http_proxy" || k == "https_proxy" || k == "all_proxy" || k == "no_proxy" {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	var stdout limited
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	e := cmd.Run()
	lines := bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n"))
	var result map[string]any
	if len(lines) > 0 {
		json.Unmarshal(lines[len(lines)-1], &result)
	}
	if e != nil {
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
