package harmony

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// All probes are read-only. The official list selects an instance; kernel
// process birth, its actual disk and its listener independently prove it live.
// isRunning is deliberately not a shutdown proof.
type runtimeRecoveryReader struct {
	bms             func(context.Context, contracts.Device) ([]byte, error)
	run             func(context.Context, providers.Command) ([]byte, error)
	process         func(int) (providers.RuntimeProcessIdentity, bool, error)
	hostBoot        func() (string, error)
	hardware        func(context.Context, contracts.Device) (string, error)
	guest           func(context.Context, contracts.Device) ([]byte, error)
	start           func(string, string, []string) error
	materialProcess func(context.Context, contracts.PreparationRecord, contracts.Device) (uiTestProcess, error)
	shell           func(context.Context, contracts.Device, []string) ([]byte, error)
}

func (p *Provider) runtimeRecoveryReader() runtimeRecoveryReader {
	if p.runtimeReader != nil {
		return *p.runtimeReader
	}
	return runtimeRecoveryReader{bms: func(ctx context.Context, d contracts.Device) ([]byte, error) {
		return p.shell(ctx, d, []string{"bm", "dump", "-a"})
	}, run: providers.Run, process: providers.ReadRuntimeProcess, hostBoot: providers.ReadHostRuntimeBoot, hardware: p.hardwareIdentity,
		guest: func(ctx context.Context, d contracts.Device) ([]byte, error) {
			return p.shell(ctx, d, []string{"ps", "-A", "-o", "PID,NAME"})
		},
		start: p.Registry.Processes.Start, materialProcess: p.uiTestBridgeProcess, shell: p.shell}
}

func harmonyRecoveryTarget(d contracts.Device) (string, error) {
	host, port, err := net.SplitHostPort(d.DebugTarget)
	n, e := strconv.Atoi(port)
	id := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if d.Platform != "harmony" || d.Kind != "simulator" || len(id) != 64 || id != strings.ToUpper(id) || !hardwareUDID.MatchString(id) || d.PlatformIdentityRef != "harmony:"+id || err != nil || e != nil || host != "127.0.0.1" || n < 10000 || n > 16555 || strconv.Itoa(n) != port {
		return "", errors.New("HARMONY_SIMULATOR_TARGET_REQUIRED")
	}
	return port, nil
}

func recoveryInstances(raw []byte) ([]emulatorRuntime, error) {
	var list []emulatorRuntime
	if contracts.DecodeJSON(raw, &list) != nil || len(list) == 0 {
		return nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	uuid, name, path := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, i := range list {
		if !emulatorUUID.MatchString(i.UUID) || i.Name == "" || strings.TrimSpace(i.Name) != i.Name || strings.ContainsAny(i.Name, "\x00\t\r\n") || !filepath.IsAbs(i.InstancePath) || filepath.Clean(i.InstancePath) != i.InstancePath || strings.ContainsAny(i.InstancePath, "\x00\r\n") || uuid[i.UUID] || name[i.Name] || path[i.InstancePath] || i.Running != "true" && i.Running != "false" {
			return nil, errors.New("HARMONY_SIMULATOR_INSTANCE_AMBIGUOUS")
		}
		uuid[i.UUID], name[i.Name], path[i.InstancePath] = true, true, true
	}
	return list, nil
}

type runtimeFiles struct {
	names     []string
	listeners []string
}

const runtimeFileInventoryLimit = 32 << 20

// Full same-user inventory must complete successfully. An empty lsof result or
// exit status 1 is not accepted as proof that a listener or disk is unused.
func recoveryFiles(raw []byte) (map[int]runtimeFiles, error) {
	if len(raw) == 0 || len(raw) > runtimeFileInventoryLimit || raw[len(raw)-1] != '\n' {
		return nil, errors.New("HARMONY_VM_FILE_INVENTORY_UNCONFIRMED")
	}
	result := map[int]runtimeFiles{}
	pid, uid, last := 0, -1, ""
	nameSeen := false
	fileSeen, fileNeedsName := false, false
	flush := func() error {
		if pid != 0 && (uid != os.Getuid() || !nameSeen || fileNeedsName) {
			return errors.New("HARMONY_VM_FILE_OWNER_UNCONFIRMED")
		}
		return nil
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if len(line) == 0 || len(line) < 2 && line[0] != 'n' {
			return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
		}
		switch line[0] {
		case 'p':
			if err := flush(); err != nil {
				return nil, err
			}
			pidNumber, err := strconv.ParseInt(line[1:], 10, 32)
			n := int(pidNumber)
			if err != nil || n < 1 {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			if _, exists := result[n]; exists {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			pid, uid, last = n, -1, ""
			nameSeen = false
			fileSeen, fileNeedsName = false, false
			result[pid] = runtimeFiles{}
		case 'u':
			n, err := strconv.Atoi(line[1:])
			if pid == 0 || uid != -1 || err != nil {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			uid = n
		case 'n':
			if pid == 0 || uid != os.Getuid() {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			last = line[1:]
			if last == "" && !fileSeen {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			nameSeen = true
			fileNeedsName = false
			// NPOLICY/NEXUS descriptors may have an empty name. They are
			// valid inventory records, but prove no disk or socket ownership.
			if last != "" {
				f := result[pid]
				f.names = append(f.names, last)
				result[pid] = f
			}
		case 'f':
			// lsof always includes the descriptor field even when -F does not
			// explicitly request it. TCP state belongs to this file, not the
			// previous pathname from the same process.
			if pid == 0 || uid != os.Getuid() || fileNeedsName {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			last = ""
			fileSeen, fileNeedsName = true, true
		case 'T':
			if pid == 0 || last == "" {
				return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
			}
			if line == "TST=LISTEN" {
				f := result[pid]
				f.listeners = append(f.listeners, last)
				result[pid] = f
			}
		default:
			return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INVALID")
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(result[os.Getpid()].names) == 0 {
		return nil, errors.New("HARMONY_VM_FILE_INVENTORY_INCOMPLETE")
	}
	return result, nil
}

func recoveryProcesses(raw []byte) (map[int]string, error) {
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("HARMONY_VM_PROCESS_INVENTORY_UNCONFIRMED")
	}
	result := map[int]string{}
	seen := map[int]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, errors.New("HARMONY_VM_PROCESS_INVENTORY_INVALID")
		}
		// Darwin uid_t is uint32, while ps may render its signed int32
		// representation (for example nobody is -2 / 4294967294). Accept
		// either representation, then filter the complete inventory by UID.
		uid, e := strconv.ParseInt(fields[0], 10, 64)
		pidNumber, pe := strconv.ParseInt(fields[1], 10, 32)
		pid := int(pidNumber)
		if e != nil || pe != nil || uid < -1<<31 || uid > 1<<32-1 || pid < 1 || seen[pid] {
			return nil, errors.New("HARMONY_VM_PROCESS_INVENTORY_INVALID")
		}
		seen[pid] = true
		if uint32(uid) == uint32(os.Getuid()) {
			tail := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0]))
			result[pid] = strings.TrimSpace(strings.TrimPrefix(tail, fields[1]))
		}
	}
	return result, nil
}

func recoveryDisk(instance emulatorRuntime) (string, os.FileInfo, error) {
	info, err := os.Lstat(instance.InstancePath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", nil, errors.New("HARMONY_VM_INSTANCE_DIRECTORY_UNCONFIRMED")
	}
	resolved, err := filepath.EvalSymlinks(instance.InstancePath)
	if err != nil || resolved != instance.InstancePath {
		return "", nil, errors.New("HARMONY_VM_INSTANCE_DIRECTORY_UNCONFIRMED")
	}
	disk := filepath.Join(instance.InstancePath, "userdata.img.qcow2")
	info, err = os.Lstat(disk)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, errors.New("HARMONY_VM_DISK_UNCONFIRMED")
	}
	return disk, info, nil
}

func runtimePortOwners(files map[int]runtimeFiles, port string) []int {
	owners := []int{}
	for pid, f := range files {
		for _, address := range f.listeners {
			_, n, err := net.SplitHostPort(address)
			if err == nil && n == port {
				owners = append(owners, pid)
			}
		}
	}
	return owners
}
func runtimeDiskOwners(files map[int]runtimeFiles, disk string, info os.FileInfo) []int {
	owners := []int{}
	for pid, f := range files {
		for _, name := range f.names {
			// The official instance path is canonical and symlink-free. Do not
			// stat unrelated user files (including slow/offline mounts) while
			// proving ownership of this one disk.
			if name != disk {
				continue
			}
			candidate, err := os.Stat(name)
			if err == nil && os.SameFile(candidate, info) {
				owners = append(owners, pid)
				break
			}
		}
	}
	return owners
}

type measuredRuntime struct {
	instance emulatorRuntime
	runtime  providers.SimulatorRuntime
	state    string
	absent   bool
	disk     os.FileInfo
	hostBoot string
}

func (p *Provider) measureRecoveryRuntime(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime, reader runtimeRecoveryReader) (measuredRuntime, error) {
	var result measuredRuntime
	port, err := harmonyRecoveryTarget(d)
	if err != nil {
		return result, err
	}
	if old != nil {
		if err := old.Validate(d); err != nil {
			return result, err
		}
	}
	raw, err := reader.run(ctx, providers.Command{Tool: p.emulatorTool, Args: []string{"-list", "-details"}, Timeout: 5 * time.Second})
	if err != nil {
		return result, err
	}
	listed, err := recoveryInstances(raw)
	if err != nil {
		return result, err
	}
	host, err := reader.hostBoot()
	if err != nil {
		return result, err
	}
	if !emulatorUUID.MatchString(strings.ToLower(host)) {
		return result, errors.New("HARMONY_HOST_BOOT_UNCONFIRMED")
	}
	result.hostBoot = host
	raw, err = reader.run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-axww", "-o", "uid=,pid=,args="}, Timeout: 5 * time.Second})
	if err != nil {
		return result, err
	}
	processes, err := recoveryProcesses(raw)
	if err != nil {
		return result, err
	}
	raw, err = reader.run(ctx, providers.Command{Tool: p.socketTool, Args: []string{"-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-FpunT"}, Timeout: 5 * time.Second, OutputLimit: runtimeFileInventoryLimit})
	if err != nil {
		return result, err
	}
	files, err := recoveryFiles(raw)
	if err != nil {
		return result, err
	}
	portOwners := runtimePortOwners(files, port)
	if len(portOwners) > 1 {
		return result, errors.New("HARMONY_VM_LISTENER_AMBIGUOUS")
	}
	selected := 0
	for _, i := range listed {
		if old != nil && (old.VMUUID != i.UUID || old.VMName != i.Name || old.InstancePath != i.InstancePath) {
			continue
		}
		disk, info, err := recoveryDisk(i)
		if err != nil {
			if old == nil {
				continue
			}
			return result, err
		}
		owners := runtimeDiskOwners(files, disk, info)
		if old == nil && (len(owners) != 1 || len(portOwners) != 1 || owners[0] != portOwners[0]) {
			continue
		}
		selected++
		result.instance = i
		result.disk = info
		if len(owners) == 0 && len(portOwners) == 0 && old != nil {
			// A matching official startup is still a producer even before it has
			// opened its disk or socket. Reject it rather than calling it stopped.
			for _, command := range processes {
				if _, match := liveEmulatorPort(command, p.emulatorTool, i); match {
					return result, errors.New("HARMONY_VM_STARTUP_STILL_PRESENT")
				}
			}
			result.state = "Shutdown"
		} else {
			if len(owners) != 1 || len(portOwners) != 1 || owners[0] != portOwners[0] {
				return result, errors.New("HARMONY_VM_DISK_LISTENER_OWNER_MISMATCH")
			}
			pid := owners[0]
			value, exists, err := reader.process(pid)
			if err != nil || !exists || value.PID != pid || value.UID != os.Getuid() {
				return result, errors.New("HARMONY_VM_KERNEL_OWNER_UNCONFIRMED")
			}
			toolInfo, e := os.Stat(p.emulatorTool)
			exeInfo, ee := os.Stat(value.Executable)
			if e != nil || ee != nil || !toolInfo.Mode().IsRegular() || !os.SameFile(toolInfo, exeInfo) {
				return result, errors.New("HARMONY_VM_OFFICIAL_EXECUTABLE_REQUIRED")
			}
			foundPort, match := liveEmulatorPort(processes[pid], p.emulatorTool, i)
			if !match || foundPort != port {
				return result, errors.New("HARMONY_VM_STARTUP_INSTANCE_MISMATCH")
			}
			matchedListener := false
			for _, address := range files[pid].listeners {
				matchedListener = matchedListener || address == "127.0.0.1:"+port
			}
			if !matchedListener {
				return result, errors.New("HARMONY_VM_LOOPBACK_LISTENER_REQUIRED")
			}
			again, exists, e := reader.process(pid)
			if e != nil || !exists || again != value {
				return result, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
			}
			result.state = "Booted"
			result.runtime = providers.SimulatorRuntime{PlatformIdentity: d.PlatformIdentityRef, HostBootUUID: host, PID: pid, StartSeconds: value.Seconds, StartMicroseconds: value.Microseconds, Executable: value.Executable, HostUID: value.UID, VMUUID: i.UUID, VMName: i.Name, InstancePath: i.InstancePath, DebugTarget: d.DebugTarget}
			if err := result.runtime.Validate(d); err != nil {
				return result, err
			}
		}
		if old != nil {
			previous, exists, e := reader.process(old.PID)
			if e != nil {
				return result, e
			}
			result.absent = host != old.HostBootUUID || !exists || previous.PID != old.PID || previous.UID != old.HostUID || previous.Seconds != old.StartSeconds || previous.Microseconds != old.StartMicroseconds || previous.Executable != old.Executable
			if result.state == "Shutdown" && !result.absent {
				return result, errors.New("SIMULATOR_SHUTDOWN_PROCESS_UNCONFIRMED")
			}
		}
	}
	if selected != 1 {
		return result, errors.New("HARMONY_VM_RECOVERY_TARGET_AMBIGUOUS")
	}
	hostAgain, err := reader.hostBoot()
	if err != nil || host != hostAgain {
		return result, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
	}
	return result, nil
}

func recoveryRunnerAbsent(raw []byte) (bool, error) {
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return false, errors.New("HARMONY_RUNNER_INVENTORY_UNCONFIRMED")
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return false, errors.New("HARMONY_RUNNER_INVENTORY_INVALID")
	}
	absent := true
	seen := map[string]bool{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return false, errors.New("HARMONY_RUNNER_INVENTORY_INVALID")
		}
		pid, e := strconv.Atoi(fields[0])
		if e != nil || pid < 1 || seen[fields[0]] {
			return false, errors.New("HARMONY_RUNNER_INVENTORY_INVALID")
		}
		seen[fields[0]] = true
		if fields[1] == "dev.vilox.mobile" || strings.HasPrefix(fields[1], "dev.vilox.mobile:") {
			absent = false
		}
	}
	if len(seen) == 0 {
		return false, errors.New("HARMONY_RUNNER_INVENTORY_INVALID")
	}
	return absent, nil
}

func (p *Provider) inspectRuntimeRecovery(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime, reader runtimeRecoveryReader) (providers.RuntimeSnapshot, error) {
	return p.inspectRuntime(ctx, d, old, reader, false)
}

func (p *Provider) inspectRuntime(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime, reader runtimeRecoveryReader, durable bool) (providers.RuntimeSnapshot, error) {
	before, err := p.measureRecoveryRuntime(ctx, d, old, reader)
	if err != nil {
		return providers.RuntimeSnapshot{}, err
	}
	result := providers.RuntimeSnapshot{State: before.state, Instance: before.runtime, OldInstanceAbsent: before.absent, RunnerAbsent: before.state == "Shutdown", HostBootUUID: before.hostBoot}
	if durable {
		result.DiskIdentity, err = runtimeDiskIdentity(before.disk)
		if err != nil {
			return result, err
		}
	}
	if before.state == "Booted" {
		id, e := reader.hardware(ctx, d)
		if e != nil || d.PlatformIdentityRef != "harmony:"+id {
			return result, errors.New("HARMONY_VM_HARDWARE_IDENTITY_UNCONFIRMED")
		}
		raw, e := reader.guest(ctx, d)
		if e != nil {
			return result, e
		}
		result.RunnerAbsent, e = recoveryRunnerAbsent(raw)
		if e != nil {
			return result, e
		}
		id, e = reader.hardware(ctx, d)
		if e != nil || d.PlatformIdentityRef != "harmony:"+id {
			return result, errors.New("HARMONY_VM_HARDWARE_IDENTITY_CHANGED")
		}
	}
	after, err := p.measureRecoveryRuntime(ctx, d, old, reader)
	if err != nil || before.instance != after.instance || before.runtime != after.runtime || before.state != after.state || before.absent != after.absent || before.hostBoot != after.hostBoot || !os.SameFile(before.disk, after.disk) {
		return result, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
	}
	if durable {
		identity, err := runtimeDiskIdentity(after.disk)
		if err != nil || identity != result.DiskIdentity {
			return result, errors.New("HARMONY_VM_DISK_IDENTITY_CHANGED")
		}
	}
	return result, nil
}
func (p *Provider) InspectRuntimeRecovery(ctx context.Context, d contracts.Device, old *providers.SimulatorRuntime) (providers.RuntimeSnapshot, error) {
	return p.inspectRuntimeRecovery(ctx, d, old, p.runtimeRecoveryReader())
}

func (p *Provider) capturePreparationRuntimeSource(ctx context.Context, r contracts.PreparationRecord, reader runtimeRecoveryReader) (providers.SimulatorRuntimeSource, error) {
	snapshot, err := p.inspectRuntime(ctx, r.BaseDevice, nil, reader, true)
	if err != nil || snapshot.State != "Booted" || snapshot.Instance.Validate(r.BaseDevice) != nil {
		return providers.SimulatorRuntimeSource{}, errors.Join(errors.New("HARMONY_PREPARATION_RUNTIME_SOURCE_UNCONFIRMED"), err)
	}
	return providers.SimulatorRuntimeSource{Version: 1, PreparationID: r.PreparationID, DeviceID: r.DeviceID, Runtime: snapshot.Instance, Disk: snapshot.DiskIdentity}, nil
}

func (p *Provider) inspectRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource, reader runtimeRecoveryReader) (providers.RuntimeSnapshot, error) {
	if source.Version != 1 || source.PreparationID == "" || source.DeviceID != d.DeviceID || source.Runtime.Validate(d) != nil || source.Runtime.HostUID != os.Getuid() || !source.Disk.Valid() {
		return providers.RuntimeSnapshot{}, errors.New("RUNTIME_RECOVERY_SOURCE_REQUIRED")
	}
	snapshot, err := p.inspectRuntime(ctx, d, &source.Runtime, reader, true)
	if err != nil || snapshot.DiskIdentity != source.Disk {
		return snapshot, errors.Join(errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED"), err)
	}
	return snapshot, nil
}

func (p *Provider) InspectRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) (providers.RuntimeSnapshot, error) {
	return p.inspectRuntimeSource(ctx, d, source, p.runtimeRecoveryReader())
}

func (p *Provider) confirmPreparationRuntimeSource(ctx context.Context, r contracts.PreparationRecord, result *providers.PreparationResult, reader runtimeRecoveryReader) error {
	source, err := providers.PreparationRuntimeSource(r, false)
	if err != nil {
		return err
	}
	snapshot, err := p.inspectRuntimeSource(ctx, r.BaseDevice, source, reader)
	if err != nil || snapshot.State != "Booted" || snapshot.Instance != source.Runtime {
		return errors.Join(errors.New("HARMONY_PREPARATION_RUNTIME_SOURCE_CHANGED"), err)
	}
	d := result.Device
	if d.DeviceID != r.DeviceID || d.PlatformIdentityRef != source.Runtime.PlatformIdentity || d.DebugTarget != source.Runtime.DebugTarget || d.ProviderInstance == "" || d.JournalInstanceID == "" || d.ControllerBinding == "" {
		return errors.New("HARMONY_PREPARATION_RUNTIME_CONNECTION_UNCONFIRMED")
	}
	source.ProviderInstance, source.JournalInstanceID, source.ControllerBinding, source.ConnectionGeneration = d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding, d.ConnectionGeneration
	if result.Binding == nil {
		result.Binding = map[string]any{}
	}
	result.Binding[providers.SimulatorRuntimeSourceBinding] = source
	return nil
}

func (p *Provider) shutdownRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime, reader runtimeRecoveryReader) error {
	return p.shutdownRuntime(ctx, d, old, reader, nil)
}

func (p *Provider) shutdownRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime, reader runtimeRecoveryReader, source *providers.SimulatorRuntimeSource) error {
	var state providers.RuntimeSnapshot
	var err error
	if source != nil {
		state, err = p.inspectRuntimeSource(ctx, d, *source, reader)
	} else {
		state, err = p.inspectRuntimeRecovery(ctx, d, &old, reader)
	}
	if err != nil || state.State != "Booted" || state.Instance != old || !state.RunnerAbsent {
		return errors.New("RUNTIME_RECOVERY_SHUTDOWN_OWNER_CHANGED")
	}
	root, ok := emulatorInstanceRoot(old.VMName, old.InstancePath)
	if !ok {
		return errors.New("HARMONY_VM_INSTANCE_DIRECTORY_UNCONFIRMED")
	}
	_, err = reader.run(ctx, providers.Command{Tool: p.emulatorTool, Args: []string{"-stop", old.VMName, "-instancePath", root}, Timeout: 30 * time.Second})
	return err
}
func (p *Provider) ShutdownRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime) error {
	return p.shutdownRecoveryRuntime(ctx, d, old, p.runtimeRecoveryReader())
}

func (p *Provider) ShutdownRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) error {
	return p.shutdownRuntime(ctx, d, source.Runtime, p.runtimeRecoveryReader(), &source)
}

func (p *Provider) bootRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime, reader runtimeRecoveryReader) error {
	return p.bootRuntime(ctx, d, old, reader, nil)
}

func (p *Provider) bootRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime, reader runtimeRecoveryReader, source *providers.SimulatorRuntimeSource) error {
	var state providers.RuntimeSnapshot
	var err error
	if source != nil {
		state, err = p.inspectRuntimeSource(ctx, d, *source, reader)
	} else {
		state, err = p.inspectRuntimeRecovery(ctx, d, &old, reader)
	}
	if err != nil || state.State != "Shutdown" || !state.OldInstanceAbsent || !state.RunnerAbsent {
		return errors.New("RUNTIME_RECOVERY_SHUTDOWN_NOT_VERIFIED")
	}
	port, _ := harmonyRecoveryTarget(d)
	root, ok := emulatorInstanceRoot(old.VMName, old.InstancePath)
	if !ok {
		return errors.New("HARMONY_VM_INSTANCE_DIRECTORY_UNCONFIRMED")
	}
	key := fmt.Sprintf("runtime-recovery/%s/%s/%d/%d/%d", d.DeviceID, old.HostBootUUID, old.PID, old.StartSeconds, old.StartMicroseconds)
	// The official -start process is the VM. Use the existing child-process
	// registry rather than a timeout-bound command that would kill the VM.
	if err = reader.start(key, p.emulatorTool, []string{"-start", old.VMName, "-instancePath", root, "-bootmode", "coldboot", "-hdcPort", port}); err != nil {
		return err
	}
	// Wait only for facts from the single dispatched start. A deadline or an
	// uncertain probe leaves the durable boot_dispatching marker unreplayed.
	wait, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		var snapshot providers.RuntimeSnapshot
		var e error
		if source != nil {
			snapshot, e = p.inspectRuntimeSource(wait, d, *source, reader)
		} else {
			snapshot, e = p.inspectRuntimeRecovery(wait, d, &old, reader)
		}
		if e == nil && snapshot.State == "Booted" && snapshot.OldInstanceAbsent && snapshot.Instance != old && snapshot.RunnerAbsent {
			return nil
		}
		select {
		case <-wait.Done():
			return errors.New("HARMONY_VM_COLD_BOOT_UNCONFIRMED")
		case <-tick.C:
		}
	}
}
func (p *Provider) BootRecoveryRuntime(ctx context.Context, d contracts.Device, old providers.SimulatorRuntime) error {
	return p.bootRecoveryRuntime(ctx, d, old, p.runtimeRecoveryReader())
}

func (p *Provider) BootRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) error {
	return p.bootRuntime(ctx, d, source.Runtime, p.runtimeRecoveryReader(), &source)
}

func (p *Provider) CloseRuntimeSourceMaterial(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, source providers.SimulatorRuntimeSource, after providers.SimulatorRuntime) (string, error) {
	return p.closeRuntimeSourceMaterial(ctx, r, resource, source, after, p.runtimeRecoveryReader())
}

func (p *Provider) closeRuntimeSourceMaterial(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, source providers.SimulatorRuntimeSource, after providers.SimulatorRuntime, reader runtimeRecoveryReader) (string, error) {
	saved, err := providers.PreparationRuntimeSource(r, r.BindingProof["nativeIdentityVerified"] == true)
	if err != nil || saved != source || resource.Kind != "harmony_uitest_material" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || after == source.Runtime || after.Validate(r.BaseDevice) != nil {
		return "", errors.New("RUNTIME_RECOVERY_MATERIAL_SOURCE_CHANGED")
	}
	name, err := uiTestBridgeName(r)
	if err != nil {
		return "", err
	}
	verify := func() error {
		snapshot, err := p.inspectRuntimeSource(ctx, r.BaseDevice, source, reader)
		if err != nil || snapshot.State != "Booted" || snapshot.Instance != after || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent {
			return errors.New("RUNTIME_RECOVERY_MATERIAL_RUNTIME_CHANGED")
		}
		process, err := reader.materialProcess(ctx, r, r.BaseDevice)
		if err != nil || process.PID != 0 {
			return errors.New("RUNTIME_RECOVERY_MATERIAL_PROCESS_UNCONFIRMED")
		}
		return nil
	}
	if err := verify(); err != nil {
		return "", err
	}
	remote := "/data/local/tmp/" + name
	if _, err := reader.shell(ctx, r.BaseDevice, []string{"rm", "-f", remote}); err != nil {
		return "", err
	}
	script := "if [ -e " + word(remote) + " ] || [ -L " + word(remote) + " ]; then printf present; else printf absent; fi"
	raw, err := reader.shell(ctx, r.BaseDevice, []string{"sh", "-c", script})
	if err != nil || string(raw) != "absent" {
		return "", errors.New("RUNTIME_RECOVERY_MATERIAL_DELETION_UNCONFIRMED")
	}
	if err := verify(); err != nil {
		return "", err
	}
	return "runtime-source-material-removed:" + r.PreparationID, nil
}

// OpenHarmony 6.1 Release 161dd821: AfterBmsStart synchronously handles
// installation exceptions and temporary files before RegisterService publishes
// BMS RPC. A valid fresh dump is that publication barrier, not an install receipt.
// No optional bms.scanning_apps.status debug parameter is assumed on Huawei.
func (p *Provider) verifyRuntimePublication(ctx context.Context, d contracts.Device, before, after providers.SimulatorRuntime, reader runtimeRecoveryReader) (providers.RuntimePublicationBarrier, error) {
	var zero providers.RuntimePublicationBarrier
	if reader.bms == nil {
		return zero, errors.New("HARMONY_BMS_PUBLICATION_UNSUPPORTED")
	}
	first, err := p.inspectRuntimeRecovery(ctx, d, &before, reader)
	if err != nil || first.State != "Booted" || first.Instance != after || !first.OldInstanceAbsent || !first.RunnerAbsent || before == after {
		return zero, errors.New("RUNTIME_RECOVERY_NEW_INSTANCE_CHANGED")
	}
	raw, err := reader.bms(ctx, d)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(raw)
	proof := providers.RuntimePublicationBarrier{Kind: "harmony_vm_bms_rpc", Runtime: &after, ResultHash: hex.EncodeToString(sum[:]), Result: string(raw)}
	if !proof.ValidHarmony(d, after) {
		return zero, errors.New("HARMONY_BMS_PUBLICATION_UNCONFIRMED")
	}
	last, err := p.inspectRuntimeRecovery(ctx, d, &before, reader)
	if err != nil || last.State != "Booted" || last.Instance != after || !last.OldInstanceAbsent || !last.RunnerAbsent {
		return zero, errors.New("SIMULATOR_RUNTIME_CHANGED_DURING_READ")
	}
	return proof, nil
}
func (p *Provider) VerifyRuntimePublication(ctx context.Context, d contracts.Device, before, after providers.SimulatorRuntime) (providers.RuntimePublicationBarrier, error) {
	return p.verifyRuntimePublication(ctx, d, before, after, p.runtimeRecoveryReader())
}
