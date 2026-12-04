package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
)

var uiTestPreparationID = regexp.MustCompile(`^prepare_[0-9a-f]{32}$`)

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
		return "", errors.New("HARMONY_UITEST_BRIDGE_ARCHITECTURE_INVALID")
	}
}

func uiTestBridgeArtifact(path, architecture string) ([]byte, error) {
	if architecture != "arm64" && architecture != "x86_64" {
		return nil, errors.New("HARMONY_UITEST_BRIDGE_ARCHITECTURE_INVALID")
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
	raw, err := uiTestBridgeArtifact(providers.Parameter(r, "artifact"), providers.BindingString(r, "harmonyUiTestArchitecture"))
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
	remote := "/data/local/tmp/" + name
	if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", r.BaseDevice.DebugTarget, "file", "send", path, remote}}); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{Resources: providers.FinishedResources(r, index, true)}, nil
}

func uiTestBridgeRequest(ctx context.Context, r contracts.PreparationRecord, operation string) error {
	port := providers.BindingInt(r, "harmonyUiTestForwardPort")
	if port < 1024 || port > 65535 {
		return errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	return uiTestBridgeRequestAt(ctx, port, r.PreparationID, operation)
}

func uiTestBridgeRequestAt(ctx context.Context, port int, binding, operation string) error {
	if !uiTestPreparationID.MatchString(binding) {
		return errors.New("HARMONY_UITEST_BRIDGE_BINDING_REQUIRED")
	}
	method := http.MethodGet
	if operation == "close" {
		method = http.MethodPost
	} else if operation != "hello" {
		return errors.New("HARMONY_UITEST_BRIDGE_OPERATION_INVALID")
	}
	request, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d/%s/%s", port, binding, operation), nil)
	if err != nil {
		return err
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("HARMONY_UITEST_BRIDGE_UNAVAILABLE")
	}
	return nil
}

func uiTestBridgeStartFailure(ctx context.Context, phase, code string, cause error) (providers.PreparationResult, error) {
	if code == "" {
		code = errs.CodeOf(cause)
		if code == "" {
			code = "HARMONY_UITEST_BRIDGE_START_FAILED"
		}
	}
	diagnostic := map[string]any{
		"phase": phase, "code": code, "causeCodes": providers.FailureCodes(cause),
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
	if err := uiTestBridgeRequest(ctx, r, "hello"); err == nil {
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, true)}, nil
	}
	if _, err := p.shell(ctx, r.BaseDevice, []string{"uitest", "start-daemon", "singleness", "--extension-name", name, r.PreparationID, "37192"}); err != nil {
		return uiTestBridgeStartFailure(ctx, "launch", "", err)
	}
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if err := uiTestBridgeRequest(ready, r, "hello"); err == nil {
			return providers.PreparationResult{Resources: providers.FinishedResources(r, index, true)}, nil
		}
		select {
		case <-ready.Done():
			return uiTestBridgeStartFailure(ctx, "hello_readiness", "HARMONY_UITEST_BRIDGE_START_FAILED", ready.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
