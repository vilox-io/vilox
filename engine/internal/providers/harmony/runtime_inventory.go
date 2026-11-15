package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DevEco's official `emulator -list -details` describes local instances.
// A TCP connect key alone never identifies a simulator: a forwarded physical
// device can have the same address shape. Only a running instance with an
// explicit port that matches a connected HDC target supplies that proof.
type emulatorRuntime struct {
	Name         string `json:"name"`
	UUID         string `json:"uuid"`
	Running      string `json:"isRunning"`
	Port         string `json:"hw.hdc.port"`
	Architecture string `json:"hw.cpu.arch"`
	InstancePath string `json:"instancePath"`
	hostPID      int
	hostStart    string
}

var emulatorUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var emulatorArchitecture = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,64}$`)

func parseEmulatorInventory(raw []byte) (map[string]emulatorRuntime, []providers.DiscoveryFailure, error) {
	var instances []emulatorRuntime
	if contracts.DecodeJSON(raw, &instances) != nil || instances == nil {
		return nil, nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	result := map[string]emulatorRuntime{}
	failures := []providers.DiscoveryFailure{}
	identities := map[string]int{}
	for _, instance := range instances {
		identities[instance.UUID]++
	}
	ambiguous := map[string]bool{}
	for _, instance := range instances {
		if !emulatorUUID.MatchString(instance.UUID) || instance.Running != "true" && instance.Running != "false" || identities[instance.UUID] != 1 {
			failures = append(failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_INSTANCE_UNCONFIRMED"})
			continue
		}
		if instance.Running != "true" {
			continue
		}
		port, err := strconv.Atoi(instance.Port)
		// The installed official CLI documents -hdcPort as 10000..16555.
		if err != nil || port < 10000 || port > 16555 || strconv.Itoa(port) != instance.Port {
			failures = append(failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PORT_UNCONFIRMED"})
			continue
		}
		target := "127.0.0.1:" + instance.Port
		if _, duplicate := result[target]; duplicate || ambiguous[target] {
			delete(result, target)
			ambiguous[target] = true
			failures = append(failures, providers.DiscoveryFailure{Kind: "simulator", DebugTarget: target, Code: "HARMONY_SIMULATOR_PORT_AMBIGUOUS"})
			continue
		}
		result[target] = instance
	}
	return result, failures, nil
}

func (p *Provider) simulatorInventory(ctx context.Context) (map[string]emulatorRuntime, []providers.DiscoveryFailure, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.emulatorTool, Args: []string{"-list", "-details"}, Timeout: 3 * time.Second})
	if err != nil {
		return nil, nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNAVAILABLE")
	}
	instances, failures, err := parseEmulatorInventory(raw)
	if err != nil {
		return nil, nil, err
	}
	// DevEco's running flag and saved port may disagree with its live process.
	// Establish live instances from the exact executable, startup arguments and
	// owned listener, then validate the combined inventory. Keep original data
	// for every instance that has no such independent runtime proof.
	var listed []emulatorRuntime
	if contracts.DecodeJSON(raw, &listed) != nil {
		return nil, nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	live, liveErr := p.liveEmulators(ctx, listed)
	if liveErr != nil {
		failures = append(failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PROCESS_UNCONFIRMED"})
		return instances, failures, nil
	}
	for _, instance := range live {
		for index := range listed {
			if listed[index].UUID == instance.UUID {
				listed[index].Running = "true"
				listed[index].Port = instance.Port
			}
		}
	}
	merged, err := json.Marshal(listed)
	if err != nil {
		return nil, nil, err
	}
	result, failures, err := parseEmulatorInventory(merged)
	if err != nil {
		return nil, nil, err
	}
	for target, observed := range live {
		if instance, ok := result[target]; ok && instance.UUID == observed.UUID {
			instance.hostPID, instance.hostStart = observed.hostPID, observed.hostStart
			result[target] = instance
		}
	}
	return result, failures, nil
}

// The official inventory names the instance directory. The CLI's instancePath
// flag instead selects its parent and appends the requested name itself.
func emulatorInstanceRoot(name, path string) (string, bool) {
	if name == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) != name || strings.ContainsAny(path, "\x00\r\n") {
		return "", false
	}
	return filepath.Dir(path), true
}

func liveEmulatorPort(command, tool string, instance emulatorRuntime) (string, bool) {
	if instance.Name == "" || strings.TrimSpace(instance.Name) != instance.Name || strings.ContainsAny(instance.Name, "\t\r\n\x00") {
		return "", false
	}
	var tail string
	for _, operation := range []string{"-start", "-hvd"} {
		if rest, ok := strings.CutPrefix(command, tool+" "+operation+" "+instance.Name+" "); ok {
			tail = rest
			break
		}
	}
	// ps renders argv without quoting. The official instance directory may
	// contain spaces; consume that exact metadata value before parsing flags.
	if strings.Contains(tail, "-instancePath ") {
		root, ok := emulatorInstanceRoot(instance.Name, instance.InstancePath)
		if !ok || strings.Count(tail, "-instancePath ") != 1 {
			return "", false
		}
		needle := "-instancePath " + root
		at := strings.Index(tail, needle)
		if at < 0 || at > 0 && tail[at-1] != ' ' || at+len(needle) < len(tail) && tail[at+len(needle)] != ' ' {
			return "", false
		}
		tail = tail[:at] + tail[at+len(needle):]
	}
	fields := strings.Fields(tail)
	port := ""
	seen := map[string]bool{}
	for index := 0; index < len(fields); index += 2 {
		if index+1 >= len(fields) || seen[fields[index]] {
			return "", false
		}
		seen[fields[index]] = true
		switch fields[index] {
		case "-hdcPort":
			n, err := strconv.Atoi(fields[index+1])
			if err != nil || n < 10000 || n > 16555 || strconv.Itoa(n) != fields[index+1] {
				return "", false
			}
			port = fields[index+1]
		case "-bootmode":
			if mode := fields[index+1]; mode != "coldboot" && mode != "snapshot" && mode != "reset" {
				return "", false
			}
		default:
			return "", false
		}
	}
	return port, port != ""
}

func (p *Provider) emulatorProcess(ctx context.Context, pid string) (string, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-ww", "-p", pid, "-o", "lstart=,comm="}, Timeout: time.Second})
	fields := strings.Fields(string(raw))
	if err != nil || len(fields) < 6 || strings.Join(fields[5:], " ") != p.emulatorTool {
		return "", errors.New("HARMONY_SIMULATOR_EXECUTABLE_UNCONFIRMED")
	}
	start := strings.Join(fields[:5], " ")
	if _, err := time.Parse("Mon Jan 2 15:04:05 2006", start); err != nil {
		return "", errors.New("HARMONY_SIMULATOR_PROCESS_START_UNCONFIRMED")
	}
	return start, nil
}

func emulatorListener(raw []byte, pid, port string) bool {
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return false
	}
	owner, listener, address := "", false, ""
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if len(line) < 2 {
			return false
		}
		switch line[0] {
		case 'p':
			if owner != "" {
				return false
			}
			owner = line[1:]
		case 'n':
			address = line[1:]
		case 'T':
			listener = listener || line == "TST=LISTEN" && address == "127.0.0.1:"+port
		}
	}
	return owner == pid && listener
}

func (p *Provider) liveEmulators(ctx context.Context, listed []emulatorRuntime) (map[string]emulatorRuntime, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-axww", "-o", "uid=,pid=,args="}, Timeout: time.Second})
	if err != nil || len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_UNAVAILABLE")
	}
	identities := map[string]int{}
	for _, instance := range listed {
		identities[instance.UUID]++
	}
	result := map[string]emulatorRuntime{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_INVALID")
		}
		uid, uidErr := strconv.Atoi(fields[0])
		pid, pidErr := strconv.Atoi(fields[1])
		if uidErr != nil || pidErr != nil || pid < 1 {
			return nil, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_INVALID")
		}
		if uid != os.Getuid() {
			continue
		}
		command := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0])), fields[1]))
		for _, instance := range listed {
			if instance.Running != "false" && instance.Running != "true" || !emulatorUUID.MatchString(instance.UUID) || identities[instance.UUID] != 1 {
				continue
			}
			port, match := liveEmulatorPort(command, p.emulatorTool, instance)
			if !match {
				continue
			}
			before, err := p.emulatorProcess(ctx, fields[1])
			if err != nil {
				return nil, err
			}
			listeners, err := providers.Run(ctx, providers.Command{Tool: p.socketTool, Args: []string{"-nP", "-a", "-p", fields[1], "-iTCP:" + port, "-sTCP:LISTEN", "-FpnT"}, Timeout: time.Second})
			if err != nil || !emulatorListener(listeners, fields[1], port) {
				return nil, errors.New("HARMONY_SIMULATOR_LISTENER_UNCONFIRMED")
			}
			after, err := p.emulatorProcess(ctx, fields[1])
			if err != nil || before != after {
				return nil, errors.New("HARMONY_SIMULATOR_PROCESS_CHANGED")
			}
			target := "127.0.0.1:" + port
			if _, exists := result[target]; exists {
				return nil, errors.New("HARMONY_SIMULATOR_PORT_AMBIGUOUS")
			}
			instance.Port = port
			instance.hostPID, instance.hostStart = pid, before
			result[target] = instance
		}
	}
	return result, nil
}

// HostCaptureSource reuses official instance/argv/listener discovery, then binds
// its selected PID to the public kernel birth time. The second observation
// brackets native boot verification; neither a stale HDC endpoint nor a reused
// executable path establishes a simulator process lifetime.
func (p *Provider) HostCaptureSource(ctx context.Context, d contracts.Device) (providers.HostCaptureSource, error) {
	if d.Platform != "harmony" || d.Kind != "simulator" || d.DeviceID == "" || d.ConnectionGeneration == "" || !validBootIdentity(d.BootIdentity) {
		return providers.HostCaptureSource{}, errors.New("HARMONY_HOST_CAPTURE_SIMULATOR_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return providers.HostCaptureSource{}, err
	}
	hostBoot, err := providers.ReadHostRuntimeBoot()
	if err != nil || !emulatorUUID.MatchString(strings.ToLower(hostBoot)) {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_BOOT_UNCONFIRMED")
	}
	instances, _, err := p.simulatorInventory(ctx)
	if err != nil {
		return providers.HostCaptureSource{}, err
	}
	instance, ok := instances[d.DebugTarget]
	if _, validPath := emulatorInstanceRoot(instance.Name, instance.InstancePath); !ok || !validPath || instance.hostPID <= 1 || instance.hostStart == "" {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_PROCESS_UNCONFIRMED")
	}
	before, exists, err := providers.ReadRuntimeProcess(instance.hostPID)
	if err != nil || !exists || before.UID != os.Getuid() || before.Seconds == 0 || before.Microseconds >= 1_000_000 || before.Executable != p.emulatorTool {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_PROCESS_UNCONFIRMED")
	}
	_, local, err := p.hdcInventory(ctx)
	if err != nil || !local[d.DebugTarget] {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_LOCAL_CARRIER_UNCONFIRMED")
	}
	boot, err := p.bootFromNative(ctx, d, true)
	if err != nil {
		return providers.HostCaptureSource{}, err
	}
	if boot != d.BootIdentity {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_BOOT_CHANGED")
	}
	current, _, err := p.simulatorInventory(ctx)
	if err != nil {
		return providers.HostCaptureSource{}, err
	}
	if observed, ok := current[d.DebugTarget]; !ok || observed != instance {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_PROCESS_CHANGED")
	}
	after, exists, err := providers.ReadRuntimeProcess(instance.hostPID)
	if err != nil || !exists || before != after {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_PROCESS_CHANGED")
	}
	currentHostBoot, err := providers.ReadHostRuntimeBoot()
	if err != nil || currentHostBoot != hostBoot {
		return providers.HostCaptureSource{}, errors.New("HARMONY_SIMULATOR_HOST_BOOT_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return providers.HostCaptureSource{}, err
	}
	return providers.HostCaptureSource{DeviceID: d.DeviceID, PlatformIdentityRef: d.PlatformIdentityRef,
		BootIdentity: boot, ConnectionGeneration: d.ConnectionGeneration, InstanceUUID: instance.UUID,
		InstancePath: instance.InstancePath, DebugTarget: d.DebugTarget, HostBoot: hostBoot,
		PID: before.PID, UID: before.UID, ProcessStartSeconds: before.Seconds,
		ProcessStartMicroseconds: before.Microseconds, ExecutablePath: before.Executable}, nil
}

func (p *Provider) hdcInventory(ctx context.Context) (providers.Discovery, map[string]bool, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"list", "targets", "-v"}, Timeout: 3 * time.Second})
	if err != nil {
		return providers.Discovery{}, nil, err
	}
	return parseHDCTargets(raw)
}

func parseHDCTargets(raw []byte) (providers.Discovery, map[string]bool, error) {
	report := providers.Discovery{Devices: []contracts.Device{}, CompletedKinds: []string{}, Failures: []providers.DiscoveryFailure{}}
	local := map[string]bool{}
	text := strings.TrimSpace(string(raw))
	if text == "[Empty]" {
		return report, local, nil
	}
	if text == "" {
		return report, nil, errors.New("HARMONY_HDC_INVENTORY_UNCONFIRMED")
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		// Official HDC adds its literal identifier as a fifth column. Both
		// installed SDK formats describe the same four connection facts.
		if len(fields) != 4 && (len(fields) != 5 || fields[4] != "hdc") {
			return providers.Discovery{}, nil, errors.New("HARMONY_HDC_INVENTORY_UNCONFIRMED")
		}
		if fields[0] == "" || seen[fields[0]] || strings.ContainsAny(fields[0], "\x00\r\n") {
			return providers.Discovery{}, nil, errors.New("HARMONY_HDC_INVENTORY_UNCONFIRMED")
		}
		seen[fields[0]] = true
		carrier := "unknown"
		switch fields[1] {
		case "USB":
			carrier = "usb"
		case "TCP":
			carrier = "network"
		case "UART":
		default:
			return providers.Discovery{}, nil, errors.New("HARMONY_HDC_INVENTORY_UNCONFIRMED")
		}
		if fields[2] != "Connected" {
			code := "HARMONY_TARGET_NOT_CONNECTED"
			if fields[2] == "Unauthorized" {
				code = "HARMONY_TARGET_UNAUTHORIZED"
			}
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: "unknown", DebugTarget: fields[0], Code: code})
			continue
		}
		local[fields[0]] = fields[3] == "localhost"
		// HDC reports USB only for its USB device carrier. A TCP endpoint alone
		// cannot distinguish a phone from an emulator; emulator identity is
		// established separately from the owned emulator process inventory.
		kind := "unknown"
		if carrier == "usb" {
			kind = "physical"
		}
		report.Devices = append(report.Devices, contracts.Device{Platform: "harmony", Kind: kind, Architectures: []string{}, DebugTarget: fields[0], PlatformIdentityRef: "harmony:" + fields[0], Epoch: "1",
			Readiness: map[string]contracts.Readiness{"debug": {Status: "unknown", Basis: "connected HDC carrier observed; native preparation and runtime kind remain separate"}, "program": {Status: "unknown", Basis: "not yet probed"}, "native": {Status: "unknown", Basis: "not yet probed"}, "proxy": {Status: "unknown", Basis: "independent traffic configuration"}},
			Presence:  contracts.DevicePresence{Carriers: []contracts.DeviceCarrier{{DebugTarget: fields[0], Kind: carrier, State: "available"}}}, Capabilities: map[string]contracts.Capability{}})
	}
	return report, local, nil
}
