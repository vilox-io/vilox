package ios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// The native runner can live for hours. Keep its last diagnostic bytes, not an
// ever-growing stdout file. Hash and byte count describe the full drained stream.
const runnerTailBytes = 64 << 10
const runnerKeyTailBytes = 16 << 10
const runnerLineBytes = 8 << 10
const runnerReceiptLimit = 256 << 10
const runnerSummaryLimit = 64 << 10

type runnerOutput struct {
	Tail           []byte          `json:"tail"`
	TotalBytes     int64           `json:"totalBytes"`
	SHA256         string          `json:"sha256"`
	Truncated      bool            `json:"truncated"`
	KeyDiagnostics runnerKeyOutput `json:"keyDiagnostics"`
}
type runnerTail struct {
	mu     sync.Mutex
	data   []byte
	total  int64
	digest hash.Hash
	key    runnerKeyTail
}

// Key diagnostics are a filtered byte stream of bounded native log lines in
// source order. A final fragment is explicitly flagged. Oversized source lines
// (including any unclassified content) are counted and excluded in full; the
// original stream still hashes every source byte.
type runnerKeyOutput struct {
	Tail             []byte `json:"tail"`
	TotalBytes       int64  `json:"totalBytes"`
	SHA256           string `json:"sha256"`
	Truncated        bool   `json:"truncated"`
	TotalLines       int64  `json:"totalLines"`
	OversizedLines   int64  `json:"oversizedLines"`
	OversizedBytes   int64  `json:"oversizedBytes"`
	UnterminatedLine bool   `json:"unterminatedLine"`
}
type runnerKeyTail struct {
	data           []byte
	total          int64
	digest         hash.Hash
	lines          int64
	line           []byte
	oversized      bool
	oversizedLines int64
	oversizedBytes int64
	unterminated   bool
}

func appendRunnerTail(tail, p []byte, limit int) []byte {
	if len(p) >= limit {
		return append(tail[:0], p[len(p)-limit:]...)
	}
	if excess := len(tail) + len(p) - limit; excess > 0 {
		copy(tail, tail[excess:])
		tail = tail[:len(tail)-excess]
	}
	return append(tail, p...)
}

// Match actual Runner message prefixes, not arbitrary occurrences in Xcode
// warnings or source excerpts. The fixed event allowlist excludes observation
// capture_phase, candidate_read_plan and sample_facts traffic.
func runnerKeyLine(line []byte) bool {
	payload := bytes.TrimSpace(line)
	if i := bytes.Index(payload, []byte("ViloxAutomation-Runner[")); i >= 0 {
		end := bytes.Index(payload[i:], []byte("] "))
		if end < 0 {
			return false
		}
		payload = bytes.TrimSpace(payload[i+end+2:])
		// Unified logging may add a category after the process identity.
		if bytes.HasPrefix(payload, []byte("[")) {
			end = bytes.Index(payload, []byte("] "))
			if end < 0 {
				return false
			}
			payload = bytes.TrimSpace(payload[end+2:])
		}
	} else {
		return false
	}
	if bytes.HasPrefix(payload, []byte("Vilox execution_timing requestId=")) || bytes.HasPrefix(payload, []byte("Vilox native Runner sourceHash=")) {
		return true
	}
	if bytes.HasPrefix(payload, []byte("Vilox native diagnostic: ")) {
		payload = bytes.TrimPrefix(payload, []byte("Vilox native diagnostic: "))
		if !bytes.HasPrefix(payload, []byte("event=")) {
			return true
		}
		for _, event := range []string{"activation_owner_facts", "activation_hit_test", "activation_peer_facts", "scroll_hit_guard", "scroll_hit_test", "quiescence_begin", "quiescence_end", "quiescence_exception", "editable_capture_reject", "text_state_rejected", "lifecycle_state", "read_failure"} {
			if bytes.HasPrefix(payload, []byte("event="+event+" ")) {
				return true
			}
		}
		return false
	}
	for _, event := range []string{"act_phase_summary", "scroll_progress", "scroll_until_frame"} {
		if bytes.HasPrefix(payload, []byte("event="+event+" data=")) {
			return true
		}
	}
	return false
}
func (k *runnerKeyTail) record(line []byte) {
	if !runnerKeyLine(line) {
		return
	}
	k.total += int64(len(line))
	k.lines++
	_, _ = k.digest.Write(line)
	k.data = appendRunnerTail(k.data, line, runnerKeyTailBytes)
}
func (k *runnerKeyTail) write(p []byte) {
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		size := len(p)
		if end >= 0 {
			size = end + 1
		}
		part := p[:size]
		p = p[size:]
		if k.oversized {
			k.oversizedBytes += int64(len(part))
		} else if len(k.line)+len(part) > runnerLineBytes {
			k.oversized = true
			k.oversizedLines++
			k.oversizedBytes += int64(len(k.line) + len(part))
			k.line = k.line[:0]
		} else {
			k.line = append(k.line, part...)
		}
		if end >= 0 {
			if !k.oversized {
				k.record(k.line)
			}
			k.line = k.line[:0]
			k.oversized = false
		}
	}
}
func (k *runnerKeyTail) finish() runnerKeyOutput {
	// Terminal snapshots are taken only after the process output is drained.
	k.unterminated = k.unterminated || len(k.line) > 0 || k.oversized
	if len(k.line) > 0 {
		k.record(k.line)
		k.line = k.line[:0]
	}
	return runnerKeyOutput{Tail: append([]byte{}, k.data...), TotalBytes: k.total, SHA256: hex.EncodeToString(k.digest.Sum(nil)), Truncated: k.total > int64(len(k.data)), TotalLines: k.lines, OversizedLines: k.oversizedLines, OversizedBytes: k.oversizedBytes, UnterminatedLine: k.unterminated}
}

func newRunnerTail() *runnerTail {
	return &runnerTail{digest: sha256.New(), key: runnerKeyTail{digest: sha256.New()}}
}
func (b *runnerTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	_, _ = b.digest.Write(p)
	b.data = appendRunnerTail(b.data, p, runnerTailBytes)
	b.key.write(p)
	return n, nil
}
func (b *runnerTail) snapshot() runnerOutput {
	b.mu.Lock()
	defer b.mu.Unlock()
	return runnerOutput{Tail: append([]byte{}, b.data...), TotalBytes: b.total, SHA256: hex.EncodeToString(b.digest.Sum(nil)), Truncated: b.total > int64(len(b.data)), KeyDiagnostics: b.key.finish()}
}

type runnerDiagnosticOwner struct {
	PreparationID       string `json:"preparationId"`
	DeviceID            string `json:"deviceId"`
	PlatformIdentityRef string `json:"platformIdentityRef"`
	StudioInstance      string `json:"studioInstance"`
	ProcessKey          string `json:"processKey"`
}

func diagnosticOwner(r contracts.PreparationRecord) runnerDiagnosticOwner {
	return runnerDiagnosticOwner{r.PreparationID, r.DeviceID, r.BaseDevice.PlatformIdentityRef, r.StudioInstance, providers.ProcessKey(r)}
}

type runnerTerminal struct {
	Version        string                `json:"version"`
	Owner          runnerDiagnosticOwner `json:"owner"`
	State          string                `json:"state"`
	ProducerClosed bool                  `json:"producerClosed"`
	At             string                `json:"at"`
	ExitCode       *int                  `json:"exitCode,omitempty"`
	Signal         string                `json:"signal,omitempty"`
	Error          string                `json:"error,omitempty"`
	Stdout         runnerOutput          `json:"stdout"`
	Stderr         runnerOutput          `json:"stderr"`
}

func diagnosticPath(p *Provider, r contracts.PreparationRecord, name string) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "runner-diagnostics", name)
}
func writeRunnerReceipt(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
func readRunnerReceipt(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, runnerReceiptLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > runnerReceiptLimit {
		return errors.New("IOS_RUNNER_DIAGNOSTIC_RECEIPT_TOO_LARGE")
	}
	return contracts.DecodeJSON(raw, value)
}
func (p *Provider) startRunner(r contracts.PreparationRecord, args []string) error {
	dir := filepath.Dir(diagnosticPath(p, r, "intent.json"))
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	owner := diagnosticOwner(r)
	if err := writeRunnerReceipt(filepath.Join(dir, "intent.json"), owner); err != nil {
		return err
	}
	out, diagnostic := newRunnerTail(), newRunnerTail()
	save := func(waitErr error, started bool) error {
		receipt := runnerTerminal{Version: "2", Owner: owner, State: "exited", ProducerClosed: true, At: time.Now().UTC().Format(time.RFC3339Nano), Stdout: out.snapshot(), Stderr: diagnostic.snapshot()}
		if !started {
			receipt.State = "not_started"
		}
		if waitErr == nil {
			code := 0
			receipt.ExitCode = &code
		} else {
			receipt.Error = waitErr.Error()
			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				code := exit.ExitCode()
				receipt.ExitCode = &code
				if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					receipt.Signal = status.Signal().String()
				}
			}
		}
		return writeRunnerReceipt(filepath.Join(dir, "terminal.json"), receipt)
	}
	if err := p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.xcodeTool, args, out, diagnostic, func(err error) error { return save(err, true) }); err != nil {
		return errors.Join(err, save(err, false))
	}
	return nil
}

type runnerSummary struct {
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	Body           []byte `json:"body,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	Stdout         []byte `json:"stdout,omitempty"`
	Stderr         []byte `json:"stderr,omitempty"`
	OutputComplete bool   `json:"outputComplete"`
	ExitCode       *int   `json:"exitCode,omitempty"`
}
type runnerProducerClosure struct {
	ResourceID string `json:"resourceId"`
	Kind       string `json:"kind"`
	ProofRef   string `json:"proofRef"`
}
type runnerDiagnostic struct {
	Version          string                   `json:"version"`
	Owner            runnerDiagnosticOwner    `json:"owner"`
	Terminal         *runnerTerminal          `json:"terminal,omitempty"`
	Gap              string                   `json:"gap,omitempty"`
	Summary          runnerSummary            `json:"xcresultSummary"`
	ScopedDescriptor runnerSummary            `json:"scopedDescriptor"`
	Sessions         runnerSessionDiagnostics `json:"sessionDiagnostics"`
	ProducerClosure  []runnerProducerClosure  `json:"producerClosure"`
}

type runnerSessionDiagnostic struct {
	Path         string `json:"path"`
	SourceBytes  int64  `json:"sourceBytes"`
	SourceSHA256 string `json:"sourceSha256,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Excerpt      []byte `json:"excerpt,omitempty"`
	OmittedLines int    `json:"omittedLines"`
	Truncated    bool   `json:"truncated"`
}
type runnerSessionDiagnostics struct {
	State        string                    `json:"state"`
	Reason       string                    `json:"reason,omitempty"`
	CleanupError string                    `json:"cleanupError,omitempty"`
	Files        []runnerSessionDiagnostic `json:"files,omitempty"`
}

// Keep Apple startup structure, not the bootstrap, environment values or App
// arguments. This is an explicitly incomplete projection of the scoped input.
func runnerDescriptor(object map[string]any) map[string]any {
	result := map[string]any{}
	for key, value := range object {
		switch key {
		case "ViloxAutomation", "__xctestrun_metadata__", "TestConfigurations", "TestTargets":
			switch child := value.(type) {
			case map[string]any:
				result[key] = runnerDescriptor(child)
			case []any:
				items := []any{}
				for _, item := range child {
					if target, ok := item.(map[string]any); ok {
						items = append(items, runnerDescriptor(target))
					}
				}
				result[key] = items
			}
		case "EnvironmentVariables", "TestingEnvironmentVariables", "UITargetAppEnvironmentVariables":
			if env, ok := value.(map[string]any); ok {
				names := make([]string, 0, len(env))
				for name := range env {
					names = append(names, name)
				}
				sort.Strings(names)
				result[key] = map[string]any{"names": names, "valuesOmitted": true}
			}
		case "FormatVersion", "BlueprintName", "IsUITestBundle", "IsXCTRunnerHostedTestBundle", "UseUITargetAppProvidedByTests", "TestInteropMode", "TestHostBundleIdentifier", "TestHostPath", "TestBundlePath", "UITargetAppPath", "UITargetAppBundleIdentifier", "DependentProductPaths", "TestTimeoutsEnabled", "DefaultTestExecutionTimeAllowance", "MaximumTestExecutionTimeAllowance":
			result[key] = value
		}
	}
	return result
}

func (p *Provider) runnerStartupDiagnostics(ctx context.Context, r contracts.PreparationRecord) (descriptor runnerSummary, sessions runnerSessionDiagnostics) {
	descriptor = runnerSummary{State: "unavailable", Reason: "IOS_RUNNER_SCOPED_DESCRIPTOR_MISSING"}
	sessions = runnerSessionDiagnostics{State: "unavailable", Reason: "IOS_XCRESULT_SESSION_MISSING"}
	var scoped map[string]any
	if err := readRunnerReceipt(filepath.Join(providers.PreparationDir(p.Registry, r), "run.json"), &scoped); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			descriptor.Reason = "IOS_RUNNER_SCOPED_DESCRIPTOR_UNREADABLE"
		}
		// Without the exact scoped environment, a Session excerpt cannot be
		// checked for the bootstrap value. Do not substitute another input.
		sessions.Reason = "IOS_RUNNER_SESSION_REDACTION_SOURCE_MISSING"
		return descriptor, sessions
	}
	body, err := json.Marshal(runnerDescriptor(scoped))
	if err != nil || len(body) > runnerSummaryLimit {
		descriptor.Reason = "IOS_RUNNER_SCOPED_DESCRIPTOR_INVALID"
		return descriptor, sessions
	}
	digest := sha256.Sum256(body)
	descriptor = runnerSummary{State: "available", Body: body, SHA256: hex.EncodeToString(digest[:]), OutputComplete: false}
	// configureTestRun injects precisely this bootstrap field. Redact its
	// complete encoded/JSON forms, never ordinary Apple values such as "1" or
	// "YES": replacing those would corrupt the original NSError/peer reason.
	var private []string
	var bootstrapValues func(any)
	bootstrapValues = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, child := range v {
				if key == "VILOX_CONNECTION_BASE64" {
					if encoded, ok := child.(string); ok && encoded != "" {
						private = append(private, encoded)
						if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(decoded) > 0 {
							private = append(private, string(decoded))
						}
					}
				} else {
					bootstrapValues(child)
				}
			}
		case []any:
			for _, child := range v {
				bootstrapValues(child)
			}
		}
	}
	bootstrapValues(scoped)
	if len(private) == 0 {
		sessions.Reason = "IOS_RUNNER_SESSION_REDACTION_SOURCE_MISSING"
		return descriptor, sessions
	}
	resultPath := filepath.Join(providers.PreparationDir(p.Registry, r), "result.xcresult")
	if _, err = os.Stat(resultPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			sessions.Reason = "IOS_XCRESULT_SESSION_SOURCE_UNREADABLE"
		}
		return descriptor, sessions
	}
	temporary, err := os.MkdirTemp(providers.PreparationDir(p.Registry, r), ".session-export-")
	if err != nil {
		sessions.Reason = "IOS_RUNNER_SESSION_EXPORT_DIRECTORY_FAILED"
		return descriptor, sessions
	}
	// Apple's exporter has no per-file/byte selection. Its transient output
	// remains inside this 0700 preparation and is removed on every return;
	// only the bounded selected excerpts below enter Evidence. The caller's
	// existing cleanup deadline and Run's command/output limits still apply.
	defer func() {
		if os.RemoveAll(temporary) != nil {
			sessions.CleanupError = "IOS_RUNNER_SESSION_EXPORT_CLEANUP_FAILED"
		}
	}()
	exported := filepath.Join(temporary, "diagnostics")
	if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"xcresulttool", "export", "diagnostics", "--path", resultPath, "--output-path", exported}, OutputLimit: runnerSummaryLimit}); err != nil {
		sessions.Reason = "IOS_RUNNER_SESSION_EXPORT_FAILED"
		return descriptor, sessions
	}
	err = filepath.WalkDir(exported, func(path string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "Session-ViloxAutomation-") || !strings.HasSuffix(entry.Name(), ".log") {
			return nil
		}
		if len(sessions.Files) == 4 {
			return errors.New("IOS_RUNNER_SESSION_FILE_LIMIT")
		}
		relative, _ := filepath.Rel(exported, path)
		item := runnerSessionDiagnostic{Path: relative}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			item.Reason = "IOS_RUNNER_SESSION_NOT_REGULAR"
		} else {
			item.SourceBytes = info.Size()
			if info.Size() > runnerReceiptLimit {
				item.Reason = "IOS_RUNNER_SESSION_TOO_LARGE"
			} else {
				var raw []byte
				file, openErr := os.Open(path)
				if openErr == nil {
					raw, err = io.ReadAll(io.LimitReader(file, runnerReceiptLimit+1))
					err = errors.Join(err, file.Close())
				} else {
					err = openErr
				}
				if err != nil || len(raw) > runnerReceiptLimit || int64(len(raw)) != info.Size() {
					item.Reason = "IOS_RUNNER_SESSION_READ_FAILED"
				} else {
					digest := sha256.Sum256(raw)
					item.SourceSHA256 = hex.EncodeToString(digest[:])
					for _, line := range bytes.SplitAfter(raw, []byte{'\n'}) {
						lower := strings.ToLower(string(line))
						if len(line) == 0 {
							continue
						}
						// Preserve this Session's startup handshake and errors;
						// configuration dumps are excluded from the excerpt.
						if strings.Contains(lower, "environment") || strings.Contains(lower, "vilox_connection") || strings.Contains(lower, "arguments") {
							item.OmittedLines++
							continue
						}
						for _, value := range private {
							line = bytes.ReplaceAll(line, []byte(value), []byte("<redacted>"))
						}
						item.Truncated = item.Truncated || len(item.Excerpt)+len(line) > runnerTailBytes
						item.Excerpt = appendRunnerTail(item.Excerpt, line, runnerTailBytes)
					}
					if len(item.Excerpt) == 0 {
						item.Reason = "IOS_RUNNER_SESSION_NO_MATCHING_DIAGNOSTICS"
					}
				}
			}
		}
		sessions.Files = append(sessions.Files, item)
		return nil
	})
	if err != nil {
		sessions.State, sessions.Reason = "partial", "IOS_RUNNER_SESSION_SCAN_INCOMPLETE"
	} else if len(sessions.Files) > 0 {
		sessions.State, sessions.Reason = "available", ""
		for _, item := range sessions.Files {
			if item.Reason != "" || item.Truncated {
				sessions.State = "partial"
			}
		}
	}
	return descriptor, sessions
}

func (p *Provider) runnerSummary(ctx context.Context, r contracts.PreparationRecord) (runnerSummary, error) {
	path := filepath.Join(providers.PreparationDir(p.Registry, r), "result.xcresult")
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_MISSING"}, nil
	}
	if err != nil {
		return runnerSummary{}, err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"xcresulttool", "get", "test-results", "summary", "--path", path}, OutputLimit: runnerSummaryLimit})
	if ctx.Err() != nil {
		return runnerSummary{}, ctx.Err()
	}
	if err != nil {
		result := runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_SUMMARY_FAILED"}
		var failure *providers.CommandError
		if errors.As(err, &failure) {
			result.Stdout = failure.Stdout
			result.Stderr = failure.Stderr
			result.OutputComplete = failure.OutputComplete
			code := failure.ExitCode
			result.ExitCode = &code
		}
		return result, nil
	}
	if !json.Valid(raw) {
		return runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_SUMMARY_INVALID", Stdout: raw, OutputComplete: true}, nil
	}
	digest := sha256.Sum256(raw)
	code := 0
	return runnerSummary{State: "available", Body: raw, SHA256: hex.EncodeToString(digest[:]), OutputComplete: true, ExitCode: &code}, nil
}

func (p *Provider) InspectPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	var result providers.PreparationDiagnostics
	if resource.Kind != "private_material" || resource.ResourceID != r.PreparationID+":private_material" || resource.OwnerID != r.PreparationID || resource.OwnerScope != "studio" || resource.DeviceID != r.DeviceID {
		return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	owner := diagnosticOwner(r)
	diagnostic := runnerDiagnostic{Version: "2", Owner: owner}
	for _, res := range r.Resources {
		if res.Kind == "private_material" {
			continue
		}
		if res.OwnerID != r.PreparationID || res.OwnerScope != "studio" || res.DeviceID != r.DeviceID {
			return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
		}
		if res.Status != "closed" || res.ProofRef == "" {
			return result, errors.New("IOS_RUNNER_PRODUCER_NOT_RETIRED")
		}
		diagnostic.ProducerClosure = append(diagnostic.ProducerClosure, runnerProducerClosure{res.ResourceID, res.Kind, res.ProofRef})
	}
	var intent runnerDiagnosticOwner
	err := readRunnerReceipt(diagnosticPath(p, r, "intent.json"), &intent)
	if errors.Is(err, os.ErrNotExist) {
		// Failed startup can precede launcher creation. Preserve the actual gap;
		// historical launcher absence alone cannot reconstruct its output or exit.
		diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_SOURCE_MISSING"
	} else {
		if err != nil {
			return result, err
		}
		if intent != owner {
			return result, errors.New("IOS_RUNNER_DIAGNOSTIC_OWNER_MISMATCH")
		}
		var terminal runnerTerminal
		err = readRunnerReceipt(diagnosticPath(p, r, "terminal.json"), &terminal)
		if errors.Is(err, os.ErrNotExist) {
			// Retirement is proven by the independently closed resources above.
			// A missing terminal receipt cannot reconstruct output or an exit,
			// but must not prevent checkpointing that exact diagnostic gap.
			diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_TERMINAL_MISSING"
		} else {
			if err != nil {
				return result, errors.Join(errors.New("IOS_RUNNER_DIAGNOSTIC_TERMINAL_UNAVAILABLE"), err)
			}
			if terminal.Version != "2" || terminal.Owner != owner || !terminal.ProducerClosed || (terminal.State != "exited" && terminal.State != "not_started") {
				return result, errors.New("IOS_RUNNER_DIAGNOSTIC_TERMINAL_INVALID")
			}
			for _, output := range []runnerOutput{terminal.Stdout, terminal.Stderr} {
				if output.TotalBytes < int64(len(output.Tail)) || len(output.Tail) > runnerTailBytes || output.Truncated != (output.TotalBytes > int64(len(output.Tail))) || len(output.SHA256) != 64 {
					return result, errors.New("IOS_RUNNER_DIAGNOSTIC_OUTPUT_INVALID")
				}
				key := output.KeyDiagnostics
				if key.TotalBytes < int64(len(key.Tail)) || len(key.Tail) > runnerKeyTailBytes || key.Truncated != (key.TotalBytes > int64(len(key.Tail))) || len(key.SHA256) != 64 || key.TotalLines < 0 || key.OversizedLines < 0 || key.OversizedBytes < 0 || key.TotalBytes+key.OversizedBytes > output.TotalBytes || (key.OversizedLines == 0) != (key.OversizedBytes == 0) {
					return result, errors.New("IOS_RUNNER_DIAGNOSTIC_KEY_OUTPUT_INVALID")
				}
			}
			diagnostic.Terminal = &terminal
		}
	}
	diagnostic.Summary, err = p.runnerSummary(ctx, r)
	if err != nil {
		return result, err
	}
	if diagnostic.Terminal != nil && (diagnostic.Terminal.ExitCode == nil || *diagnostic.Terminal.ExitCode != 0) {
		diagnostic.ScopedDescriptor, diagnostic.Sessions = p.runnerStartupDiagnostics(ctx, r)
	} else {
		diagnostic.ScopedDescriptor.State, diagnostic.Sessions.State = "not_requested", "not_requested"
	}
	raw, err := json.Marshal(diagnostic)
	if err != nil {
		return result, err
	}
	result.ProducerClosed = true
	result.Items = []providers.PreparationDiagnostic{{Kind: "ios-runner-diagnostic", Bytes: raw, Metadata: map[string]string{"preparationId": r.PreparationID, "deviceId": r.DeviceID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": owner.ProcessKey}}}
	return result, nil
}

// Private deletion receives only the checkpointed preparation. It must not
// proceed when publication failed or when a caller skipped Authority's gate.
func requireRunnerDiagnosticCheckpoint(r contracts.PreparationRecord, resource contracts.ResourceClosure) error {
	raw, err := json.Marshal(resource.Metadata["diagnosticEvidence"])
	var refs []providers.PreparationDiagnosticReference
	if err != nil || contracts.DecodeJSON(raw, &refs) != nil {
		return errors.New("IOS_RUNNER_DIAGNOSTICS_NOT_PERSISTED")
	}
	for _, ref := range refs {
		if ref.Kind == "ios-runner-diagnostic" && ref.EvidenceID != "" && len(ref.SHA256) == 64 && ref.Metadata["preparationId"] == r.PreparationID && ref.Metadata["deviceId"] == r.DeviceID && ref.Metadata["processKey"] == providers.ProcessKey(r) {
			return nil
		}
	}
	return errors.New("IOS_RUNNER_DIAGNOSTICS_NOT_PERSISTED")
}
