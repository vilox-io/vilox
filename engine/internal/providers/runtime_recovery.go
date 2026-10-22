package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// SimulatorRuntime measures the host process owning one simulator incarnation,
// not a guest boot nonce. HostBootUUID disambiguates host PID reuse.
type SimulatorRuntime struct {
	PlatformIdentity  string `json:"platformIdentity"`
	HostBootUUID      string `json:"hostBootUuid"`
	PID               int    `json:"pid"`
	StartSeconds      uint64 `json:"startSeconds"`
	StartMicroseconds uint64 `json:"startMicroseconds"`
	Executable        string `json:"executable"`
	HostUID           int    `json:"hostUid,omitempty"`
	VMUUID            string `json:"vmUuid,omitempty"`
	VMName            string `json:"vmName,omitempty"`
	InstancePath      string `json:"instancePath,omitempty"`
	DebugTarget       string `json:"debugTarget,omitempty"`
}

func (r SimulatorRuntime) Validate(d contracts.Device) error {
	if d.Kind != "simulator" || r.PlatformIdentity != d.PlatformIdentityRef || r.PID <= 1 || r.StartSeconds == 0 || r.StartMicroseconds >= 1000000 || !simulatorUUID.MatchString(strings.ToUpper(r.HostBootUUID)) || !filepath.IsAbs(r.Executable) || strings.ContainsAny(r.Executable, "\x00\r\n") {
		return errors.New("SIMULATOR_RUNTIME_IDENTITY_REQUIRED")
	}
	switch d.Platform {
	case "ios":
		id, ok := IOSSimulatorUDID(d.PlatformIdentityRef)
		if ok && d.DebugTarget == id && filepath.Base(r.Executable) == "launchd_sim" && r.VMUUID == "" && r.VMName == "" && r.InstancePath == "" && r.DebugTarget == "" {
			return nil
		}
	case "harmony":
		host, port, err := net.SplitHostPort(d.DebugTarget)
		n, parseErr := strconv.Atoi(port)
		if err == nil && parseErr == nil && host == "127.0.0.1" && n >= 10000 && n <= 16555 && strconv.Itoa(n) == port && r.DebugTarget == d.DebugTarget && harmonyRuntimeIdentity.MatchString(d.PlatformIdentityRef) && simulatorUUID.MatchString(strings.ToUpper(r.VMUUID)) && r.VMUUID == strings.ToLower(r.VMUUID) && r.VMName != "" && strings.TrimSpace(r.VMName) == r.VMName && !strings.ContainsAny(r.VMName, "\x00\t\r\n") && filepath.IsAbs(r.InstancePath) && filepath.Clean(r.InstancePath) == r.InstancePath && !strings.ContainsAny(r.InstancePath, "\x00\r\n") && strings.EqualFold(filepath.Base(r.Executable), "emulator") && r.HostUID >= 0 {
			return nil
		}
	}
	return errors.New("SIMULATOR_RUNTIME_IDENTITY_REQUIRED")
}

var harmonyRuntimeIdentity = regexp.MustCompile(`^harmony:[A-F0-9]{64}$`)

// RuntimeProcessIdentity comes from the host kernel, independently of process
// arguments and simulator metadata. UID and microsecond birth prevent PID reuse
// or argument spoofing from establishing ownership.
type RuntimeProcessIdentity struct {
	PID                   int
	UID                   int
	Seconds, Microseconds uint64
	Executable            string
}

type RuntimeSnapshot struct {
	State             string              `json:"state"`
	Instance          SimulatorRuntime    `json:"instance"`
	OldInstanceAbsent bool                `json:"oldInstanceAbsent"`
	RunnerAbsent      bool                `json:"runnerAbsent"`
	DiskIdentity      RuntimeDiskIdentity `json:"diskIdentity,omitempty,omitzero"`
	HostBootUUID      string              `json:"hostBootUuid,omitempty"`
}

// RuntimeDiskIdentity survives disk writes but rejects replacement, including
// reuse of an inode. Birth and generation are kernel facts, not file contents.
type RuntimeDiskIdentity struct {
	Device           int64  `json:"device,string"`
	Inode            uint64 `json:"inode,string"`
	Generation       uint32 `json:"generation,string"`
	BirthSeconds     int64  `json:"birthSeconds,string"`
	BirthNanoseconds int64  `json:"birthNanoseconds,string"`
}

func (d RuntimeDiskIdentity) Valid() bool {
	return d.Device != 0 && d.Inode != 0 && d.BirthSeconds > 0 && d.BirthNanoseconds >= 0 && d.BirthNanoseconds < 1000000000
}

// SimulatorRuntimeSource is recorded before effects and confirmed against the
// actual native connection before control is published. It is never backfilled.
type SimulatorRuntimeSource struct {
	Version              int                 `json:"version"`
	PreparationID        string              `json:"preparationId"`
	DeviceID             string              `json:"deviceId"`
	Runtime              SimulatorRuntime    `json:"runtime"`
	Disk                 RuntimeDiskIdentity `json:"disk"`
	ProviderInstance     string              `json:"providerInstance,omitempty"`
	JournalInstanceID    string              `json:"journalInstanceId,omitempty"`
	ControllerBinding    string              `json:"controllerBinding,omitempty"`
	ConnectionGeneration string              `json:"connectionGeneration,omitempty"`
}

func (s RuntimeSnapshot) ProvesStopped(source SimulatorRuntimeSource) bool {
	return s.State == "Shutdown" && s.OldInstanceAbsent && s.RunnerAbsent && s.Instance == (SimulatorRuntime{}) && source.Disk.Valid() && s.DiskIdentity == source.Disk && simulatorUUID.MatchString(strings.ToUpper(s.HostBootUUID))
}

const SimulatorRuntimeSourceBinding = "harmonySimulatorRuntimeSource"

func PreparationRuntimeSource(r contracts.PreparationRecord, connected bool) (SimulatorRuntimeSource, error) {
	var s SimulatorRuntimeSource
	raw, err := json.Marshal(r.BindingProof[SimulatorRuntimeSourceBinding])
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err != nil || decoder.Decode(&s) != nil || s.Version != 1 || s.PreparationID == "" || s.PreparationID != r.PreparationID || s.DeviceID != r.DeviceID || r.BaseDevice.DeviceID != r.DeviceID || r.BaseDevice.Platform != "harmony" || s.Runtime.Validate(r.BaseDevice) != nil || !s.Disk.Valid() {
		return s, errors.New("RUNTIME_RECOVERY_SOURCE_REQUIRED")
	}
	if connected {
		d := r.CandidateDevice
		if d.DeviceID != r.DeviceID || d.PreparationID != "" && d.PreparationID != r.PreparationID || s.Runtime.Validate(d) != nil || s.ProviderInstance == "" || s.JournalInstanceID == "" || s.ControllerBinding == "" || s.ProviderInstance != d.ProviderInstance || s.JournalInstanceID != d.JournalInstanceID || s.ControllerBinding != d.ControllerBinding || s.ConnectionGeneration != d.ConnectionGeneration {
			return s, errors.New("RUNTIME_RECOVERY_SOURCE_CONNECTION_CHANGED")
		}
	} else if s.ProviderInstance != "" || s.JournalInstanceID != "" || s.ControllerBinding != "" || s.ConnectionGeneration != "" {
		return s, errors.New("RUNTIME_RECOVERY_SOURCE_ALREADY_BOUND")
	}
	return s, nil
}

// Harmony requires the source recorded by preparation. Other platforms use
// their own RuntimeRecoveryAdapter identity and shutdown proofs.
type RuntimeSourceAdapter interface {
	InspectRuntimeSource(context.Context, contracts.Device, SimulatorRuntimeSource) (RuntimeSnapshot, error)
	ShutdownRuntimeSource(context.Context, contracts.Device, SimulatorRuntimeSource) error
	BootRuntimeSource(context.Context, contracts.Device, SimulatorRuntimeSource) error
	CloseRuntimeSourceMaterial(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, SimulatorRuntimeSource, SimulatorRuntime) (string, error)
}

type RuntimeRecoveryMaterial struct {
	Artifact           string         `json:"artifact"`
	ArtifactHash       string         `json:"artifactHash"`
	TestArtifact       string         `json:"testArtifact,omitempty"`
	TestArtifactHash   string         `json:"testArtifactHash,omitempty"`
	Products           []ProductEntry `json:"products"`
	RunnerHash         string         `json:"runnerHash"`
	TeamID             string         `json:"teamId,omitempty"`
	FrozenArtifact     string         `json:"frozenArtifact,omitempty"`
	FrozenHash         string         `json:"frozenHash,omitempty"`
	FrozenTestArtifact string         `json:"frozenTestArtifact,omitempty"`
	FrozenTestHash     string         `json:"frozenTestHash,omitempty"`
	FrozenProducts     []ProductEntry `json:"frozenProducts,omitempty"`
}

// RuntimeRecoveryAdapter separates read-only evidence, local artifact snapshots,
// and the two exact-target mutations. Authority durably owns every dispatch.
type RuntimeRecoveryAdapter interface {
	InspectRuntimeRecovery(context.Context, contracts.Device, *SimulatorRuntime) (RuntimeSnapshot, error)
	PlanRuntimeRecoveryMaterial(context.Context, contracts.Device, Preparation) (RuntimeRecoveryMaterial, error)
	FreezeRuntimeRecoveryMaterial(context.Context, contracts.Device, string, RuntimeRecoveryMaterial) (RuntimeRecoveryMaterial, error)
	VerifyRuntimeRecoveryMaterial(context.Context, contracts.Device, RuntimeRecoveryMaterial) error
	ShutdownRecoveryRuntime(context.Context, contracts.Device, SimulatorRuntime) error
	BootRecoveryRuntime(context.Context, contracts.Device, SimulatorRuntime) error
}

// RuntimePublicationBarrier records a fresh service RPC inside one measured VM
// incarnation. It proves publication, never guest kernel continuity or an old
// install outcome. Physical-device boot proofs use their separate boot contract.
type RuntimePublicationBarrier struct {
	Kind       string            `json:"kind"`
	Runtime    *SimulatorRuntime `json:"runtime,omitempty"`
	ResultHash string            `json:"resultHash,omitempty"`
	Result     string            `json:"result,omitempty"`
}

func (p RuntimePublicationBarrier) ValidHarmony(d contracts.Device, after SimulatorRuntime) bool {
	if d.Platform != "harmony" || p.Kind != "harmony_vm_bms_rpc" || p.Runtime == nil || *p.Runtime != after || p.Runtime.Validate(d) != nil || len(p.Result) == 0 || len(p.Result) >= 4<<20 || !strings.HasSuffix(p.Result, "\n") || strings.ContainsAny(p.Result, "\x00\r") {
		return false
	}
	sum := sha256.Sum256([]byte(p.Result))
	if p.ResultHash != hex.EncodeToString(sum[:]) {
		return false
	}
	users := map[int]bool{}
	packages := map[string]bool{}
	group := false
	count := 0
	for _, line := range strings.Split(strings.TrimSuffix(p.Result, "\n"), "\n") {
		if strings.HasPrefix(line, "ID: ") && strings.HasSuffix(line, ":") {
			id := strings.TrimSuffix(strings.TrimPrefix(line, "ID: "), ":")
			user, err := strconv.Atoi(id)
			if err != nil || user < 0 || user > 2147483647 || strconv.Itoa(user) != id || users[user] {
				return false
			}
			users[user] = true
			packages = map[string]bool{}
			group = true
			continue
		}
		if !group || !strings.HasPrefix(line, "\t") {
			return false
		}
		name := strings.TrimPrefix(line, "\t")
		if !harmonyPublishedBundle.MatchString(name) || packages[name] {
			return false
		}
		packages[name] = true
		count++
	}
	return len(users) > 0 && count > 0
}

var harmonyPublishedBundle = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type RuntimePublicationAdapter interface {
	VerifyRuntimePublication(context.Context, contracts.Device, SimulatorRuntime, SimulatorRuntime) (RuntimePublicationBarrier, error)
}
