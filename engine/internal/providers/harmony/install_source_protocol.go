package harmony

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const harmonyInstallationSource = "harmony-install-source"
const installSourceRecordLimit = 4 << 20

// installSourcePlan is private platform data shared by preparation, management
// and native installation. Each caller supplies its original owner identity;
// only Native uses providers.LifecycleSourceSpec/NativeCommand.
type installSourcePlan struct {
	SourceID     string           `json:"sourceId"`
	OwnerKind    string           `json:"ownerKind"`
	OwnerID      string           `json:"ownerId"`
	RequestHash  string           `json:"requestHash"`
	WorkspaceID  string           `json:"workspaceId"`
	Device       contracts.Device `json:"device"`
	Operation    string           `json:"operation"`
	AppID        string           `json:"appId"`
	Artifact     string           `json:"artifact"`
	ArtifactHash string           `json:"artifactHash"`
	ArtifactSize string           `json:"artifactSize"`
	Deadline     string           `json:"deadline"`
}

type installSourceBinding struct {
	Plan           installSourcePlan `json:"plan"`
	Root           string            `json:"root"`
	Stage          string            `json:"stage"`
	JobHash        string            `json:"jobHash,omitempty"`
	ScriptHash     string            `json:"scriptHash,omitempty"`
	RootIdentity   string            `json:"rootIdentity,omitempty"`
	WorkerIdentity string            `json:"workerIdentity,omitempty"`
	ReadyHash      string            `json:"readyHash,omitempty"`
	PID            string            `json:"pid,omitempty"`
	Birth          string            `json:"birth,omitempty"`
	UID            string            `json:"uid,omitempty"`
}

type installSourcePhase struct {
	Kind                string `json:"kind"`
	IntentHash          string `json:"intentHash"`
	Stdout              []byte `json:"stdout"`
	Stderr              []byte `json:"stderr"`
	ExitCode            int    `json:"exitCode"`
	ReceiptHash         string `json:"receiptHash"`
	Outcome             string `json:"outcome"`
	ErrorCode           string `json:"errorCode,omitempty"`
	OutputComplete      bool   `json:"outputComplete"`
	NotDispatchedReason string `json:"notDispatchedReason,omitempty"`
}

type installSourceSnapshot struct {
	Evidence        map[string][]byte    `json:"evidence,omitempty"`
	Binding         installSourceBinding `json:"binding"`
	Decision        string               `json:"decision"`
	DecisionHash    string               `json:"decisionHash,omitempty"`
	Phases          []installSourcePhase `json:"phases"`
	Outcome         string               `json:"outcome"`
	Proof           string               `json:"proof,omitempty"`
	DoneAt          string               `json:"doneAt,omitempty"`
	DoneHash        string               `json:"doneHash,omitempty"`
	ProducerClosed  bool                 `json:"producerClosed"`
	MaterialClosed  bool                 `json:"materialClosed"`
	FailureStage    string               `json:"failureStage,omitempty"`
	FailureCauses   []string             `json:"failureCauses,omitempty"`
	TerminalReceipt []byte               `json:"terminalReceipt,omitempty"`
}

func sourceHash(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func sourceJSONHash(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return sourceHash(raw), nil
}

func sourceHex(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(decoded) == value
}

func sourceDecimal(value string, positive bool) bool {
	n, err := strconv.ParseUint(value, 10, 64)
	return err == nil && strconv.FormatUint(n, 10) == value && (!positive || n > 0)
}

func sourceDirectoryIdentity(value string) bool {
	parts := strings.Split(value, ":")
	if len(parts) != 5 || parts[4] != "700" {
		return false
	}
	for i, part := range parts[:4] {
		if !sourceDecimal(part, i < 2) {
			return false
		}
	}
	return true
}

func validateInstallSourcePlan(plan installSourcePlan) error {
	if plan.SourceID == "" || plan.OwnerID == "" || !sourceHex(plan.RequestHash) ||
		plan.Device.Platform != "harmony" || plan.Device.DeviceID == "" ||
		plan.Device.DebugTarget == "" || strings.ContainsAny(plan.Device.DebugTarget, " \t\r\n\x00") ||
		len(strings.TrimPrefix(plan.Device.PlatformIdentityRef, "harmony:")) != 64 ||
		!hardwareUDID.MatchString(strings.TrimPrefix(plan.Device.PlatformIdentityRef, "harmony:")) ||
		!strings.HasPrefix(plan.Device.PlatformIdentityRef, "harmony:") ||
		!filepath.IsAbs(plan.Artifact) || filepath.Clean(plan.Artifact) != plan.Artifact || !providers.ValidAppID(plan.AppID) || !sourceHex(plan.ArtifactHash) || !sourceDecimal(plan.ArtifactSize, true) {
		return errors.New("HARMONY_INSTALL_SOURCE_SPEC_INVALID")
	}
	if plan.Operation != "install" && plan.Operation != "reinstall" {
		return errors.New("HARMONY_INSTALL_SOURCE_OPERATION_INVALID")
	}
	if plan.OwnerKind != "preparation" && plan.OwnerKind != "management" && plan.OwnerKind != "native" {
		return errors.New("HARMONY_INSTALL_SOURCE_OWNER_INVALID")
	}
	if _, err := time.Parse(time.RFC3339Nano, plan.Deadline); err != nil {
		return errors.New("HARMONY_INSTALL_SOURCE_DEADLINE_INVALID")
	}
	return nil
}

func plannedInstallSource(plan installSourcePlan) (installSourceBinding, error) {
	if err := validateInstallSourcePlan(plan); err != nil {
		return installSourceBinding{}, err
	}
	identity, err := sourceJSONHash([]string{plan.OwnerKind, plan.OwnerID, plan.SourceID, plan.RequestHash})
	if err != nil {
		return installSourceBinding{}, err
	}
	return installSourceBinding{Plan: plan, Root: "/data/local/tmp/vilox-install-source-" + identity, Stage: "planned", ScriptHash: sourceHash([]byte(installationScript))}, nil
}

func validateInstallSourceBinding(binding installSourceBinding) error {
	planned, err := plannedInstallSource(binding.Plan)
	if err != nil || binding.Root != planned.Root {
		return errors.New("HARMONY_INSTALL_SOURCE_BINDING_MISMATCH")
	}
	switch binding.Stage {
	case "planned", "directory_created", "material_uploaded", "prepared", "start_submitted", "ready":
	default:
		return errors.New("HARMONY_INSTALL_SOURCE_STAGE_INVALID")
	}
	if binding.RootIdentity != "" && !sourceDirectoryIdentity(binding.RootIdentity) {
		return errors.New("HARMONY_INSTALL_SOURCE_ROOT_INVALID")
	}
	if binding.JobHash != "" && !sourceHex(binding.JobHash) {
		return errors.New("HARMONY_INSTALL_SOURCE_JOB_INVALID")
	}
	if binding.ScriptHash != "" && !sourceHex(binding.ScriptHash) {
		return errors.New("HARMONY_INSTALL_SOURCE_SCRIPT_INVALID")
	}
	if binding.Stage == "ready" {
		if !sourceDirectoryIdentity(binding.RootIdentity) || !sourceDirectoryIdentity(binding.WorkerIdentity) ||
			!sourceHex(binding.ReadyHash) || !sourceHex(binding.JobHash) || !sourceDecimal(binding.PID, true) ||
			!sourceDecimal(binding.Birth, true) || !sourceDecimal(binding.UID, false) {
			return errors.New("HARMONY_INSTALL_SOURCE_READY_INVALID")
		}
		root, worker := strings.Split(binding.RootIdentity, ":"), strings.Split(binding.WorkerIdentity, ":")
		if root[0] != worker[0] || root[2] != binding.UID || worker[2] != binding.UID {
			return errors.New("HARMONY_INSTALL_SOURCE_READY_OWNER_MISMATCH")
		}
	}
	return nil
}

// HDC's text channel cannot carry arbitrary NUL bytes. The fixed installation
// script emits bounded hex records with exact length and SHA; partial output is
// never a successful receipt. Missing records express absence of proof only.
func parseInstallSourceRecords(raw []byte) (map[string][]byte, error) {
	allowed := map[string]bool{"job": true, "prepared": true, "ready": true, "claim/owner": true, "claim/decision": true, "claim/retired": true, "phase0.intent": true, "phase0.not-dispatched": true, "phase0.result": true, "phase0.stdout": true, "phase0.stderr": true, "phase1.intent": true, "phase1.not-dispatched": true, "phase1.result": true, "phase1.stdout": true, "phase1.stderr": true, "done": true}
	return parseInstallSourceRecordSet(raw, allowed)
}

func parseInstallSourceRecordSet(raw []byte, allowed map[string]bool) (map[string][]byte, error) {
	if len(raw) > installSourceRecordLimit || len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("HARMONY_INSTALL_SOURCE_CAPTURE_INCOMPLETE")
	}
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	records := map[string][]byte{}
	for index := 0; index < len(lines); index++ {
		fields := strings.Fields(lines[index])
		if len(fields) < 2 || !allowed[fields[1]] {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_INVALID")
		}
		name := fields[1]
		if _, exists := records[name]; exists {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_DUPLICATE")
		}
		if fields[0] == "missing" && len(fields) == 2 {
			records[name] = nil
			continue
		}
		if len(fields) != 4 || fields[0] != "record" || !sourceDecimal(fields[2], false) || !sourceHex(fields[3]) {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_INVALID")
		}
		size, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil || size > installSourceRecordLimit {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_BUDGET")
		}
		encoded := strings.Builder{}
		complete := false
		for index++; index < len(lines); index++ {
			if lines[index] == "end" {
				complete = true
				break
			}
			for _, part := range strings.Fields(lines[index]) {
				if len(part) != 2 || encoded.Len()+2 > int(size)*2 {
					return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_SIZE_MISMATCH")
				}
				encoded.WriteString(part)
			}
		}
		body, err := hex.DecodeString(encoded.String())
		if !complete || err != nil || len(body) != int(size) || sourceHash(body) != fields[3] {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_RECORD_HASH_MISMATCH")
		}
		if body == nil {
			body = []byte{}
		}
		records[name] = body
	}
	return records, nil
}

func sourceRecordMismatch(name string) error {
	return fmt.Errorf("HARMONY_INSTALL_SOURCE_%s_MISMATCH", strings.ToUpper(strings.ReplaceAll(name, "/", "_")))
}
