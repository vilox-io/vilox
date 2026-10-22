package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/elf"
	"dev.vilox/engine/internal/contracts"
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

var uiTestPreparationID = regexp.MustCompile(`^prepare_[A-Za-z0-9]+$`)
var uiTestBinding = regexp.MustCompile(`^[0-9a-f]{32}$`)
var uiTestHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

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
	if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", providers.DebugTarget(r.BaseDevice), "file", "send", path, remote}}); err != nil {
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
	SourceHash        string `json:"sourceHash"`
	ControllerBinding string `json:"controllerBinding"`
	PID               int    `json:"pid"`
}

func uiTestBridgeRequest(ctx context.Context, r contracts.PreparationRecord, operation string, expectedPID int) (uiTestBridgeIdentity, error) {
	port := providers.BindingInt(r, "harmonyUiTestForwardPort")
	binding := providers.BindingString(r, "controllerBinding")
	source := providers.BindingString(r, "harmonyUiTestSourceHash")
	if port < 1024 || port > 65535 || !uiTestBinding.MatchString(binding) || !uiTestHash.MatchString(source) {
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
	if err != nil || len(bytes) > 4096 || response.StatusCode != http.StatusOK || json.Unmarshal(bytes, &value) != nil || value.SourceHash != source || value.ControllerBinding != binding || value.PID < 1 || expectedPID != 0 && value.PID != expectedPID {
		return uiTestBridgeIdentity{}, errors.New("HARMONY_UITEST_BRIDGE_IDENTITY_UNCONFIRMED")
	}
	return value, nil
}
func (p *Provider) startUiTestBridge(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if !uiTestBinding.MatchString(providers.BindingString(r, "controllerBinding")) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestSourceHash")) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestArtifactHash")) {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return providers.PreparationResult{}, err
	}
	if _, err = p.shell(ctx, r.BaseDevice, []string{"uitest", "start-daemon", "singleness", "--extension-name", name, providers.BindingString(r, "controllerBinding"), "37192"}); err != nil {
		return providers.PreparationResult{}, err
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
			return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_START_UNCONFIRMED")
		case <-time.After(50 * time.Millisecond):
		}
	}
	process, err := p.uiTestBridgeProcess(ready, r, r.BaseDevice)
	if err != nil || process.PID != identity.PID {
		return providers.PreparationResult{}, errors.New("HARMONY_UITEST_BRIDGE_PROCESS_UNCONFIRMED")
	}
	if err = p.verifyPreparationIdentity(ready, r); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{Binding: map[string]any{"harmonyUiTestPID": process.PID, "harmonyUiTestProcessStart": process.Start}, Resources: providers.FinishedResources(r, index, "pinned-uitest-bridge:"+r.PreparationID, true)}, nil
}

type uiTestProcess struct {
	PID       int
	Start     string
	Arguments string
}

// Only this preparation's single UiTest bridge is considered. Other
// applications' UiTest processes remain outside this cleanup.
func (p *Provider) uiTestBridgeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (uiTestProcess, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return uiTestProcess{}, err
	}
	if !uiTestBinding.MatchString(providers.BindingString(r, "controllerBinding")) {
		return uiTestProcess{}, errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	raw, err := p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return uiTestProcess{}, err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_INVENTORY_INVALID")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_INVENTORY_INVALID")
	}
	var owned uiTestProcess
	seen := map[uint64]bool{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_INVENTORY_INVALID")
		}
		pid, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil || pid < 1 || strconv.FormatUint(pid, 10) != fields[0] || seen[pid] {
			return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_INVENTORY_INVALID")
		}
		seen[pid] = true
		if fields[1] != "uitest" {
			continue
		}
		// HDC's text reply truncates embedded NUL bytes. Encode cmdline on
		// the device; a one-word text reply must never prove process absence.
		raw, err := p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + fields[0] + "/cmdline"})
		if err != nil {
			return uiTestProcess{}, err
		}
		args, err := uiTestProcessArguments(raw)
		if err != nil {
			return uiTestProcess{}, err
		}
		if len(args) < 2 || filepath.Base(args[0]) != "uitest" {
			return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_IDENTITY_UNCONFIRMED")
		}
		for _, arg := range args {
			if arg == name {
				expected := []string{"start-daemon", "singleness", "--extension-name", name, providers.BindingString(r, "controllerBinding"), "37192"}
				if len(args) != len(expected)+1 || strings.Join(args[1:], "\x00") != strings.Join(expected, "\x00") {
					return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
				}
				if owned.PID != 0 {
					return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_AMBIGUOUS")
				}
				start, err := p.uiTestProcessStart(ctx, carrier, int(pid))
				if err != nil {
					return uiTestProcess{}, err
				}
				owned = uiTestProcess{PID: int(pid), Start: start, Arguments: hex.EncodeToString([]byte(strings.Join(args, "\x00") + "\x00"))}
			}
		}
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
	return p.closeUiTestBridgeResourceOn(ctx, r, resource, r.BaseDevice, false)
}

// The selected carrier transports reads and exact owned effects; it never
// changes the preparation's original forwarding or local producer ownership.
func (p *Provider) closeUiTestBridgeResourceOn(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, replacement bool) (string, error) {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return "", err
	}
	if !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestSourceHash")) || !uiTestHash.MatchString(providers.BindingString(r, "harmonyUiTestArtifactHash")) {
		return "", errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	boot, err := p.uiTestBridgeCarrierBoot(ctx, r, carrier, replacement)
	if err != nil {
		return "", err
	}
	process, err := p.uiTestBridgeProcess(ctx, r, carrier)
	if err != nil {
		return "", err
	}
	// A different trusted kernel can prove that the recorded source is gone,
	// but never grants ownership to stop a process from that new kernel.
	if oldBoot := providers.BindingString(r, "harmonyBootIdentity"); oldBoot != "" && boot != oldBoot && process.PID != 0 {
		return "", errors.New("HARMONY_UITEST_PROCESS_PRESENT_AFTER_BOOT")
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
			if replacement {
				err = p.signalUiTestBridgeProcess(ctx, r, carrier, process, boot)
			} else {
				_, err = uiTestBridgeRequest(ctx, r, "hello", process.PID)
				if err == nil {
					var current uiTestProcess
					current, err = p.uiTestBridgeProcess(ctx, r, carrier)
					if err == nil && current != process {
						err = errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
					}
				}
				if err == nil {
					var currentBoot string
					currentBoot, err = p.uiTestBridgeCarrierBoot(ctx, r, carrier, false)
					if err == nil && currentBoot != boot {
						err = errors.New("HARMONY_UITEST_CLOSURE_BOOT_CHANGED")
					}
				}
				if err == nil {
					_, err = uiTestBridgeRequest(ctx, r, "close", process.PID)
				}
			}
			if err != nil {
				return "", err
			}
			ended, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			for {
				current, err := p.uiTestBridgeProcess(ended, r, carrier)
				if err != nil {
					return "", err
				}
				if current.PID == 0 {
					break
				}
				if current != process {
					return "", errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
				}
				select {
				case <-ended.Done():
					return "", errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED")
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
	currentBoot, err := p.uiTestBridgeCarrierBoot(ctx, r, carrier, replacement)
	if err != nil {
		return "", err
	}
	if currentBoot != boot {
		return "", errors.New("HARMONY_UITEST_CLOSURE_BOOT_CHANGED")
	}
	return "owned-uitest-bridge-closed:" + resource.Kind + ":" + r.PreparationID, nil
}

func (p *Provider) uiTestBridgeCarrierBoot(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, replacement bool) (string, error) {
	expected := providers.BindingString(r, "harmonyUDID")
	if !hardwareUDID.MatchString(expected) || carrier.PlatformIdentityRef != "harmony:"+expected {
		return "", errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return "", err
	}
	if !replacement && providers.BindingString(r, "harmonyBootIdentity") == "" {
		return "", nil
	}
	boot, err := p.Boot(ctx, carrier)
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("HARMONY_UITEST_BOOT_UNCONFIRMED")
	}
	if replacement && boot != r.CandidateDevice.BootIdentity {
		return "", errors.New("HARMONY_PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
	}
	return boot, nil
}

// The original loopback forward can be unavailable on a replacement carrier.
// Use one normal TERM for the exact source process, guarded on the device by
// the same kernel, birth tick, complete NUL-safe argv and frozen ELF digest.
// A lost launch response does not require inventing a PID in the record.
func (p *Provider) signalUiTestBridgeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, process uiTestProcess, boot string) error {
	name, err := uiTestBridgeName(r)
	if err != nil {
		return err
	}
	if !bootUUID.MatchString(boot) || process.PID < 1 || process.Start == "" || process.Arguments == "" {
		return errors.New("HARMONY_UITEST_PROCESS_SIGNAL_IDENTITY_REQUIRED")
	}
	pid := strconv.Itoa(process.PID)
	remote := "/data/local/tmp/" + name
	script := "set -eu; " +
		"[ \"$(cat /proc/sys/kernel/random/boot_id)\" = " + word(boot) + " ] || exit 31; " +
		"value=$(cat /proc/" + pid + "/stat) || exit 32; value=${value##*) }; set -- $value; " +
		"[ \"$#\" -ge 20 ] && [ \"${20}\" = " + word(process.Start) + " ] || exit 33; " +
		"[ \"$(od -An -tx1 -v /proc/" + pid + "/cmdline | tr -d ' \\n\\r\\t')\" = " + word(process.Arguments) + " ] || exit 34; " +
		"set -- $(sha256sum " + word(remote) + "); [ \"$#\" -eq 2 ] && [ \"$1\" = " + word(providers.BindingString(r, "harmonyUiTestArtifactHash")) + " ] && [ \"$2\" = " + word(remote) + " ] || exit 35; " +
		"kill -TERM " + pid + "; printf signal-sent"
	raw, err := p.shell(ctx, carrier, []string{"sh", "-c", script})
	if err != nil || string(raw) != "signal-sent" {
		return errors.New("HARMONY_UITEST_PROCESS_SIGNAL_UNCONFIRMED")
	}
	return nil
}
