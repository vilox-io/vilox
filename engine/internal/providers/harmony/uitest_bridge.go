package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/elf"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var uiTestPreparationID = regexp.MustCompile(`^prepare_[0-9a-f]{32}$`)
var uiTestHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

const uiTestBridgeStopWait = 3 * time.Second

func uiTestBridgeName(r contracts.PreparationRecord) (string, error) {
	if !uiTestPreparationID.MatchString(r.PreparationID) {
		return "", errors.New("HARMONY_UITEST_BRIDGE_OWNER_INVALID")
	}
	return "vilox-uitest-" + r.PreparationID + ".so", nil
}
func (p *Provider) uiTestBridgeArchitecture(ctx context.Context, d contracts.Device) (string, error) {
	raw, err := p.shell(ctx, d, []string{"uname", "-m"})
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(string(raw)) {
	case "aarch64":
		return "arm64", nil
	case "x86_64":
		return "x86_64", nil
	default:
		return "", errors.New("HARMONY_UITEST_BRIDGE_ARCHITECTURE_UNCONFIRMED")
	}
}

// Validate the packaged native product before installing either HAP. Repeat
// against the frozen HAP when extracting, so planning is not a TOCTOU grant.
func uiTestBridgeArtifact(path, architecture string) ([]byte, error) {
	if architecture != "arm64" && architecture != "x86_64" {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_ARCHITECTURE_UNCONFIRMED")
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	var source *zip.File
	for _, file := range archive.File {
		if file.Name == "resources/rawfile/vilox-uitest-bridge-"+architecture+".so" {
			if source != nil {
				return nil, errors.New("HARMONY_UITEST_BRIDGE_DUPLICATE")
			}
			source = file
		}
	}
	if source == nil || source.UncompressedSize64 < 64 || source.UncompressedSize64 > 16<<20 {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_ARTIFACT_REQUIRED")
	}
	reader, err := source.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 16<<20+1))
	if err != nil || uint64(len(raw)) != source.UncompressedSize64 {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_SNAPSHOT_FAILED")
	}
	object, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer object.Close()
	if object.Class != elf.ELFCLASS64 || object.Type != elf.ET_DYN || architecture == "arm64" && object.Machine != elf.EM_AARCH64 || architecture == "x86_64" && object.Machine != elf.EM_X86_64 {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_ELF_ARCHITECTURE_MISMATCH")
	}
	if !bytes.Contains(raw, append([]byte(contracts.NativeSourceHashes["harmony"]), 0)) {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_SOURCE_MISMATCH")
	}
	return raw, nil
}

func (p *Provider) installUiTestBridge(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	raw, err := uiTestBridgeArtifact(providers.BindingString(r, "artifactSnapshot"), providers.BindingString(r, "harmonyUiTestArchitecture"))
	if err != nil {
		return providers.PreparationResult{}, err
	}
	path := filepath.Join(providers.PreparationDir(p.Registry, r), "uitest-bridge.so")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	count, copyErr := file.Write(raw)
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || count != len(raw) {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_SNAPSHOT_FAILED")
	}
	hash, err := providers.ArtifactHash(path)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if hash != providers.BindingString(r, "harmonyUiTestArtifactHash") {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_FROZEN_PRODUCT_MISMATCH")
	}
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return providers.PreparationResult{}, err
	}
	remote := "/data/local/tmp/" + name
	if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "file", "send", path, remote}}); err != nil {
		return providers.PreparationResult{}, err
	}
	output, err := p.shell(ctx, r.BaseDevice, []string{"sha256sum", remote})
	fields := strings.Fields(string(output))
	if err != nil || len(fields) != 2 || fields[0] != hash || fields[1] != remote {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_TRANSFER_UNCONFIRMED")
	}
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "uitest-bridge-sha256:"+hash, true)}, nil
}

type uiTestBridgeIdentity struct {
	SourceHash    string `json:"sourceHash"`
	PreparationID string `json:"preparationId"`
	PID           int    `json:"pid"`
}

func uiTestBridgeRequest(ctx context.Context, r contracts.PreparationRecord, operation string, expectedPID int) (uiTestBridgeIdentity, error) {
	port := providers.BindingInt(r, "harmonyUiTestForwardPort")
	binding := r.PreparationID
	source := providers.BindingString(r, "harmonyUiTestSourceHash")
	if port < 1024 || port > 65535 || !uiTestPreparationID.MatchString(binding) || !uiTestHash.MatchString(source) {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	value, err := uiTestBridgeIdentityRequest(ctx, port, binding, operation, expectedPID)
	if err != nil || value.SourceHash != source {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_IDENTITY_UNCONFIRMED")
	}
	return value, nil
}

// Read only the exact bridge endpoint carried by the current preparation. The
// source hash is validated as a wire identity here; callers that own a current
// preparation additionally bind it to their frozen source hash.
func uiTestBridgeIdentityRequest(ctx context.Context, port int, binding, operation string, expectedPID int) (uiTestBridgeIdentity, error) {
	if port < 1024 || port > 65535 || !uiTestPreparationID.MatchString(binding) {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	method := http.MethodGet
	if operation == "close" {
		method = http.MethodPost
	} else if operation != "hello" {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_OPERATION_INVALID")
	}
	request, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d/%s/%s", port, binding, operation), nil)
	if err != nil {
		return uiTestBridgeIdentity{}, err
	}
	// Control reads bypass environment/application proxies and never follow a redirect.
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return uiTestBridgeIdentity{}, err
	}
	defer response.Body.Close()
	var value uiTestBridgeIdentity
	bytes, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil || len(bytes) > 4096 || response.StatusCode != http.StatusOK || json.Unmarshal(bytes, &value) != nil || !uiTestHash.MatchString(value.SourceHash) || value.PreparationID != binding || value.PID < 1 || expectedPID != 0 && value.PID != expectedPID {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_IDENTITY_UNCONFIRMED")
	}
	return value, nil
}

// The failed step receipt checkpoints only safe diagnostics. Keep the original
// cause available to internal consumers without putting command output, argv or
// transport URLs into either the public error text or the preparation binding.
func uiTestBridgeStartFailure(ctx context.Context, phase, code string, cause error, expectedPID, actualPID int) (providers.PreparationResult, error) {
	if code == "" {
		code = errs.CodeOf(cause)
		if code == "" {
			code = "HARMONY_UITEST_BRIDGE_START_UNCONFIRMED"
		}
	}
	diagnostic := map[string]any{
		"phase": phase, "code": code, "causeCodes": providers.FailureCodes(cause),
		"expectedPID": expectedPID, "actualPID": actualPID,
		"causeContextCode": uiTestBridgeContextCode(cause), "stepContextCode": uiTestBridgeContextCode(ctx.Err()),
	}
	var command *providers.CommandError
	if errors.As(cause, &command) {
		diagnostic["commandExitCode"] = command.ExitCode
		diagnostic["commandSignaled"] = command.Signal != nil
		diagnostic["commandOutputComplete"] = command.OutputComplete
		diagnostic["commandContextCode"] = uiTestBridgeContextCode(command.ContextErr)
	}
	return providers.PreparationResult{Binding: map[string]any{"harmonyUiTestStartFailure": diagnostic}},
		&providers.PrepareError{Code: code, Cause: cause}
}

func uiTestBridgeContextCode(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "CONTEXT_DEADLINE_EXCEEDED"
	}
	if errors.Is(err, context.Canceled) {
		return "CONTEXT_CANCELLED"
	}
	return ""
}

func (p *Provider) startUiTestBridge(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if !uiTestPreparationID.MatchString(r.PreparationID) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestSourceHash")) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestArtifactHash")) {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return providers.PreparationResult{}, err
	}
	process, err := p.uiTestBridgeProcess(ctx, r, r.BaseDevice)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if process.PID != 0 {
		identity, err := uiTestBridgeRequest(ctx, r, "hello", process.PID)
		if err != nil {
			return uiTestBridgeStartFailure(ctx, "existing_process_identity", "HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED", err, process.PID, process.PID)
		}
		confirmed, err := p.uiTestBridgeProcess(ctx, r, r.BaseDevice)
		if err != nil || confirmed != process || confirmed.PID != identity.PID {
			return uiTestBridgeStartFailure(ctx, "existing_process_recheck", "HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED", errors.Join(err, errors.New("HARMONY_UITEST_BRIDGE_PROCESS_CHANGED")), identity.PID, process.PID)
		}
		pid := providers.BindingInt(r, "harmonyUiTestPID")
		start := providers.BindingString(r, "harmonyUiTestProcessStart")
		_, hasPID := r.BindingProof["harmonyUiTestPID"]
		_, hasStart := r.BindingProof["harmonyUiTestProcessStart"]
		if hasPID != hasStart || hasPID && (pid != process.PID || start != process.Start) {
			return uiTestBridgeStartFailure(ctx, "existing_process_binding", "HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED", errors.New("HARMONY_UITEST_BRIDGE_PROCESS_OWNER_CHANGED"), process.PID, process.PID)
		}
		if err = p.verifyPreparationIdentity(ctx, r); err != nil {
			return uiTestBridgeStartFailure(ctx, "existing_postlaunch_hardware_identity", "", err, identity.PID, process.PID)
		}
		return providers.PreparationResult{Binding: map[string]any{
			"harmonyUiTestPID": process.PID, "harmonyUiTestProcessStart": process.Start, "harmonyUiTestExistingProcess": true,
		}, Resources: providers.FinishedResources(r, index, "pinned-uitest-bridge:"+r.PreparationID, true)}, nil
	}
	owners, err := p.uiTestBridgeOwners(ctx, r.BaseDevice)
	if err != nil {
		return uiTestBridgeStartFailure(ctx, "singleton_inventory", "", err, 0, 0)
	}
	if len(owners) != 0 {
		for _, owner := range owners {
			if owner.PreparationID == r.PreparationID {
				return uiTestBridgeStartFailure(ctx, "singleton_owner", "HARMONY_UITEST_BRIDGE_SINGLETON_OWNED", errors.New("HARMONY_UITEST_BRIDGE_SINGLETON_OWNED"), 0, owner.Process.PID)
			}
		}
		if err = p.replaceUiTestBridgeOwners(ctx, r.BaseDevice, owners); err != nil {
			return uiTestBridgeStartFailure(ctx, "singleton_owner", "HARMONY_UITEST_BRIDGE_STOP_FAILED", errors.Join(errors.New("HARMONY_UITEST_BRIDGE_STOP_FAILED"), err), 0, owners[0].Process.PID)
		}
	}
	if _, err = p.shell(ctx, r.BaseDevice, []string{"uitest", "start-daemon", "singleness", "--extension-name", name, r.PreparationID, "37192"}); err != nil {
		return uiTestBridgeStartFailure(ctx, "launch", "", err, 0, 0)
	}
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var identity uiTestBridgeIdentity
	for {
		if identity, err = uiTestBridgeRequest(ready, r, "hello", 0); err == nil {
			break
		}
		select {
		case <-ready.Done():
			return uiTestBridgeStartFailure(ctx, "hello_readiness", "HARMONY_UITEST_BRIDGE_START_UNCONFIRMED", errors.Join(err, ready.Err()), 0, 0)
		case <-time.After(50 * time.Millisecond):
		}
	}
	// The child deadline bounds only hello readiness. Process and hardware
	// identity reads retain the caller's original preparation-step lifetime.
	cancel()
	process, err = p.uiTestBridgeProcess(ctx, r, r.BaseDevice)
	if err != nil {
		return uiTestBridgeStartFailure(ctx, "process_identity", "HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED", err, identity.PID, process.PID)
	}
	if process.PID != identity.PID {
		return uiTestBridgeStartFailure(ctx, "process_identity", "HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED", errors.New("HARMONY_UITEST_BRIDGE_PID_MISMATCH"), identity.PID, process.PID)
	}
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return uiTestBridgeStartFailure(ctx, "postlaunch_hardware_identity", "", err, identity.PID, process.PID)
	}
	return providers.PreparationResult{Binding: map[string]any{"harmonyUiTestPID": process.PID, "harmonyUiTestProcessStart": process.Start}, Resources: providers.FinishedResources(r, index, "pinned-uitest-bridge:"+r.PreparationID, true)}, nil
}

type uiTestProcess struct {
	PID       int
	Start     string
	Arguments string
}

type uiTestBridgeProcessOwner struct {
	PreparationID string
	Name          string
	RemotePort    string
	Process       uiTestProcess
}

// UiTest start-daemon is process-global. Enumerate only exact Vilox bridge
// processes so a malformed or vendor-owned daemon is never treated as ours.
func (p *Provider) uiTestBridgeOwners(ctx context.Context, carrier contracts.Device) ([]uiTestBridgeProcessOwner, error) {
	processes, err := p.uiTestProcesses(ctx, carrier)
	if err != nil {
		return nil, err
	}
	owners := []uiTestBridgeProcessOwner{}
	for _, process := range processes {
		name := ""
		for _, arg := range process.Args {
			if strings.HasPrefix(arg, "vilox-uitest-") {
				name = arg
				break
			}
		}
		if name == "" {
			continue
		}
		if len(process.Args) != 7 || process.Args[1] != "start-daemon" || process.Args[2] != "singleness" ||
			process.Args[3] != "--extension-name" || process.Args[4] != name || process.Args[6] != "37192" {
			return nil, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		preparationID := strings.TrimSuffix(strings.TrimPrefix(name, "vilox-uitest-"), ".so")
		if !uiTestPreparationID.MatchString(preparationID) || process.Args[5] != preparationID {
			return nil, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		start, err := p.uiTestProcessStart(ctx, carrier, process.PID)
		if err != nil {
			return nil, err
		}
		owners = append(owners, uiTestBridgeProcessOwner{
			PreparationID: preparationID,
			Name:          name,
			RemotePort:    process.Args[6],
			Process:       uiTestProcess{PID: process.PID, Start: start, Arguments: hex.EncodeToString([]byte(strings.Join(process.Args, "\x00") + "\x00"))},
		})
	}
	return owners, nil
}

// A previous Engine can leave the singleton daemon running. Its owner binding
// belongs to the old preparation, so use that binding for the bridge's own
// close protocol instead of requiring the new preparation's identity.
func (p *Provider) replaceUiTestBridgeOwners(ctx context.Context, carrier contracts.Device, owners []uiTestBridgeProcessOwner) error {
	for _, owner := range owners {
		port, err := providers.FreePort()
		if err != nil {
			return err
		}
		if err = p.closeLeftoverUiTestBridge(ctx, carrier, owner, port, uiTestBridgeStopWait); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) closeLeftoverUiTestBridge(ctx context.Context, carrier contracts.Device, owner uiTestBridgeProcessOwner, port int, wait time.Duration) (resultErr error) {
	remote := "tcp:" + owner.RemotePort
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := p.ClosePreparationForward(cleanup, contracts.PreparationRecord{BaseDevice: carrier}, port, remote); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if err := p.restoreForwardMapping(ctx, carrier, port, remote); err != nil {
		return err
	}
	_, helloErr := uiTestBridgeIdentityRequest(ctx, port, owner.PreparationID, "hello", 0)
	_, closeErr := uiTestBridgeIdentityRequest(ctx, port, owner.PreparationID, "close", 0)
	ended, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	record := contracts.PreparationRecord{PreparationID: owner.PreparationID}
	for {
		process, err := p.uiTestBridgeProcess(ended, record, carrier)
		if err != nil {
			return errors.Join(helloErr, closeErr, err)
		}
		if process.PID == 0 {
			return nil
		}
		select {
		case <-ended.Done():
			return errors.Join(errors.New("HARMONY_UITEST_BRIDGE_STOP_FAILED"), helloErr, closeErr, ended.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Only this preparation's single UiTest bridge is considered. Other
// applications' UiTest processes remain outside this cleanup.
func (p *Provider) uiTestBridgeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (uiTestProcess, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return uiTestProcess{}, err
	}
	if !uiTestPreparationID.MatchString(r.PreparationID) {
		return uiTestProcess{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	processes, err := p.uiTestProcesses(ctx, carrier)
	if err != nil {
		return uiTestProcess{}, err
	}
	var owned uiTestProcess
	for _, process := range processes {
		matches := false
		for _, arg := range process.Args {
			matches = matches || arg == name
		}
		if !matches {
			continue
		}
		expected := []string{"start-daemon", "singleness", "--extension-name", name, r.PreparationID, "37192"}
		if len(process.Args) != len(expected)+1 || strings.Join(process.Args[1:], "\x00") != strings.Join(expected, "\x00") {
			return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		if owned.PID != 0 {
			return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_AMBIGUOUS")
		}
		start, err := p.uiTestProcessStart(ctx, carrier, process.PID)
		if err != nil {
			return uiTestProcess{}, err
		}
		owned = uiTestProcess{PID: process.PID, Start: start, Arguments: hex.EncodeToString([]byte(strings.Join(process.Args, "\x00") + "\x00"))}
	}
	return owned, nil
}

func (p *Provider) uiTestProcessStart(ctx context.Context, carrier contracts.Device, pid int) (string, error) {
	raw, err := p.shell(ctx, carrier, []string{"cat", "/proc/" + strconv.Itoa(pid) + "/stat"})
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	end := strings.LastIndex(value, ") ")
	if !strings.HasPrefix(value, strconv.Itoa(pid)+" (") || end < 0 {
		return "", errors.New("HARMONY_UITEST_PROCESS_BIRTH_UNCONFIRMED")
	}
	fields := strings.Fields(value[end+2:])
	if len(fields) < 20 {
		return "", errors.New("HARMONY_UITEST_PROCESS_BIRTH_UNCONFIRMED")
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || ticks == 0 || strconv.FormatUint(ticks, 10) != fields[19] {
		return "", errors.New("HARMONY_UITEST_PROCESS_BIRTH_UNCONFIRMED")
	}
	return fields[19], nil
}

func uiTestProcessArguments(raw []byte) ([]string, error) {
	words := strings.Fields(string(raw))
	if len(words) < 2 || len(words) > 4096 {
		return nil, errors.New("HARMONY_UITEST_PROCESS_ARGUMENTS_UNCONFIRMED")
	}
	for _, word := range words {
		if len(word) != 2 {
			return nil, errors.New("HARMONY_UITEST_PROCESS_ARGUMENTS_UNCONFIRMED")
		}
	}
	decoded, err := hex.DecodeString(strings.Join(words, ""))
	if err != nil || decoded[len(decoded)-1] != 0 {
		return nil, errors.New("HARMONY_UITEST_PROCESS_ARGUMENTS_UNCONFIRMED")
	}
	return strings.Split(string(decoded[:len(decoded)-1]), "\x00"), nil
}
func (p *Provider) closeUiTestBridgeResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.Kind == "harmony_uitest_forward" {
		return p.ClosePreparationForward(ctx, r, providers.BindingInt(r, "harmonyUiTestForwardPort"), "tcp:37192")
	}
	return p.closeUiTestBridgeResourceOn(ctx, r, resource, r.BaseDevice)
}

// The selected carrier transports reads and exact owned effects; it never
// changes the preparation's original forwarding or local producer ownership.
func (p *Provider) closeUiTestBridgeResourceOn(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	return p.closeUiTestBridgeResourceWithAdmission(ctx, r, resource, carrier, nil)
}

func (p *Provider) closeUiTestBridgeResourceWithAdmission(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, admit func(uiTestProcess) (bool, error)) (string, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return "", err
	}
	if !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestSourceHash")) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestArtifactHash")) {
		return "", errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return "", err
	}
	process, err := p.uiTestBridgeProcess(ctx, r, carrier)
	if err != nil {
		return "", err
	}
	switch resource.Kind {
	case "harmony_uitest_process":
		if process.PID != 0 {
			pid, start := providers.BindingInt(r, "harmonyUiTestPID"), providers.BindingString(r, "harmonyUiTestProcessStart")
			_, hasPID := r.BindingProof["harmonyUiTestPID"]
			_, hasStart := r.BindingProof["harmonyUiTestProcessStart"]
			// Both may be absent when launch succeeded but its response was lost.
			// The predeclared unique file, binding, source and current process are
			// still required; a partially persisted identity is never accepted.
			if hasPID || hasStart {
				if !hasPID || !hasStart || process.PID != pid || process.Start != start {
					return "", errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
				}
			}
			remote := "/data/local/tmp/" + name
			output, err := p.shell(ctx, carrier, []string{"sha256sum", remote})
			fields := strings.Fields(string(output))
			if err != nil || len(fields) != 2 || fields[0] != providers.BindingString(r, "harmonyUiTestArtifactHash") || fields[1] != remote {
				return "", errors.New("HARMONY_UITEST_BRIDGE_SOURCE_MISMATCH")
			}
			port := providers.BindingInt(r, "harmonyUiTestForwardPort")
			if port < 1024 || port > 65535 {
				return "", errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
			}
			forward, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "fport", "ls"}})
			if err != nil {
				return "", err
			}
			present, err := nativeForwardPresent(forward, r.BaseDevice.DebugTarget, "tcp:"+strconv.Itoa(port), "tcp:37192")
			if err != nil {
				return "", err
			}
			if !present {
				// The exact bridge process can outlive an HDC mapping across an
				// Engine restart. Restore only this preparation's frozen local
				// port and remote endpoint so the owned close request can be
				// delivered once; an occupied port or any identity mismatch is
				// still rejected by restoreForwardMapping.
				if err := p.restoreForwardMapping(ctx, carrier, port, "tcp:37192"); err != nil {
					return "", err
				}
			}
			if _, err := uiTestBridgeRequest(ctx, r, "hello", process.PID); err != nil {
				return "", err
			}
			current, err := p.uiTestBridgeProcess(ctx, r, carrier)
			if err != nil {
				return "", err
			}
			if current != process {
				return "", errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
			}
			// Returning from the extension's OnRun closes its listener and lets
			// the official singleness daemon exit. A lost reply may still mean
			// close was dispatched; never resend it or replace it with a signal.
			var closeErr error
			dispatch := true
			if admit != nil {
				dispatch, err = admit(process)
				if err != nil {
					return "", err
				}
			}
			if dispatch {
				_, closeErr = uiTestBridgeRequest(ctx, r, "close", process.PID)
			}
			ended, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			for {
				current, err := p.uiTestBridgeProcess(ended, r, carrier)
				if err != nil {
					return "", errors.Join(errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED"), closeErr, err)
				}
				if current.PID == 0 {
					rows, err := p.nativeSourceProcessTable(ended, carrier)
					if err != nil {
						return "", errors.Join(errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED"), closeErr, err)
					}
					if _, present := rows[process.PID]; present {
						return "", errors.Join(errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED"), closeErr)
					}
					break
				}
				if current != process {
					return "", errors.Join(errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED"), closeErr)
				}
				select {
				case <-ended.Done():
					return "", errors.Join(errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED"), closeErr, ended.Err())
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
	case "harmony_uitest_material":
		if process.PID != 0 {
			return "", errors.New("HARMONY_UITEST_MATERIAL_PROCESS_STILL_PRESENT")
		}
		remote := "/data/local/tmp/" + name
		if _, err = p.shell(ctx, carrier, []string{"rm", "-f", remote}); err != nil {
			return "", err
		}
		script := "if [ -e " + word(remote) + " ] || [ -L " + word(remote) + " ]; then printf present; else printf absent; fi"
		raw, err := p.shell(ctx, carrier, []string{"sh", "-c", script})
		if err != nil || string(raw) != "absent" {
			return "", errors.New("HARMONY_UITEST_MATERIAL_CLOSURE_UNCONFIRMED")
		}
	default:
		return "", errors.New("HARMONY_UITEST_RESOURCE_KIND_INVALID")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return "", err
	}
	return "owned-uitest-bridge-closed:" + resource.Kind + ":" + r.PreparationID, nil
}
