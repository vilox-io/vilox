package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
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
// device can have the same address shape. A running instance is classified
// only from its exact owned emulator process and that process's owned loopback
// listener. A normal boot has no saved port, so exactly one loopback listener
// supplies the default.
type emulatorRuntime struct {
	Name         string `json:"name"`
	UUID         string `json:"uuid"`
	Running      string `json:"isRunning"`
	Port         string `json:"hw.hdc.port"`
	Architecture string `json:"hw.cpu.arch"`
	InstancePath string `json:"instancePath"`
	ImageRoot    string `json:"imageRoot"`
	HostPID      int    `json:"-"`
	HostStart    string `json:"-"`
}

var emulatorUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var emulatorArchitecture = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,64}$`)

func validEmulatorPort(value string) (string, bool) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != value {
		return "", false
	}
	return value, true
}

func indexEmulatorInventory(instances []emulatorRuntime) (map[string]emulatorRuntime, []providers.DiscoveryFailure) {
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
		if _, ok := validEmulatorPort(instance.Port); !ok {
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
	return result, failures
}

// SimulatorInventory is the exported inventory proof shared with the capture
// layer. It is exactly the discovery pipeline: official instance metadata,
// the exact live executable and its owned HDC listener. Keys are HDC targets.
func (p *Provider) SimulatorInventory(ctx context.Context) (map[string]emulatorRuntime, []providers.DiscoveryFailure, error) {
	return p.simulatorInventory(ctx)
}

// HarmonySimulatorInventory projects the same proven discovery inventory into
// the capture layer's exact VM-process scope. Any discovery failure is a
// closed failure here: an unproven instance must never capture.
func (p *Provider) HarmonySimulatorInventory(ctx context.Context) (map[string]providers.HarmonySimulatorInstance, error) {
	instances, failures, err := p.simulatorInventory(ctx)
	if err != nil {
		return nil, err
	}
	if len(failures) != 0 {
		return nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	out := make(map[string]providers.HarmonySimulatorInstance, len(instances))
	for target, instance := range instances {
		if instance.HostPID == 0 {
			return nil, errors.New("HARMONY_SIMULATOR_PROCESS_UNCONFIRMED")
		}
		out[target] = providers.HarmonySimulatorInstance{UUID: instance.UUID, HostPID: instance.HostPID}
	}
	return out, nil
}

func (p *Provider) simulatorInventory(ctx context.Context) (map[string]emulatorRuntime, []providers.DiscoveryFailure, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.emulatorTool, Args: []string{"-list", "-details"}, Timeout: 3 * time.Second})
	if err != nil {
		return nil, nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNAVAILABLE")
	}
	// DevEco's running flag and saved port may disagree with its live process.
	// Establish live instances from the exact executable, startup arguments and
	// owned listener, then validate the combined inventory. Keep original data
	// for every instance that has no such independent runtime proof.
	var listed []emulatorRuntime
	if contracts.DecodeJSON(raw, &listed) != nil || listed == nil {
		return nil, nil, errors.New("HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	live, liveErr := p.liveEmulatorInventory(ctx, listed)
	for _, instance := range live.instances {
		for index := range listed {
			if listed[index].UUID == instance.UUID {
				listed[index] = instance
				listed[index].Running = "true"
				break
			}
		}
	}
	// A process that matched one official instance but failed its owned listener
	// or process-identity proof must not fall back to the stale official flags.
	for index := range listed {
		if live.failedUUIDs[listed[index].UUID] {
			listed[index].Running = "false"
		}
	}
	result, failures := indexEmulatorInventory(listed)
	failures = append(failures, live.failures...)
	if liveErr != nil {
		failures = append(failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PROCESS_UNCONFIRMED"})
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
	tail, matched := "", false
	for _, operation := range []string{"-start", "-hvd"} {
		prefix := tool + " " + operation + " " + instance.Name
		if command == prefix {
			matched = true
			break
		}
		if rest, ok := strings.CutPrefix(command, prefix+" "); ok {
			tail = rest
			matched = true
			break
		}
	}
	if !matched {
		return "", false
	}
	// ps renders argv without quoting. Match path arguments against DevEco's
	// inventory before splitting the remaining scalar arguments.
	if root, ok := emulatorInstanceRoot(instance.Name, instance.InstancePath); strings.Contains(tail, "-instancePath ") {
		if !ok {
			return "", false
		}
		if tail, ok = consumeEmulatorPath(tail, "-instancePath", root); !ok {
			return "", false
		}
	}
	if strings.Contains(tail, "-imageRoot ") {
		root := instance.ImageRoot
		if !filepath.IsAbs(root) || filepath.Clean(root) != root || strings.ContainsAny(root, "\x00\r\n") {
			return "", false
		}
		// DevEco reports the SDK directory, including when launched with its
		// system-image directory as the explicit image root.
		var ok bool
		if remaining, matched := consumeEmulatorPath(tail, "-imageRoot", filepath.Join(root, "system-image")); matched {
			tail = remaining
		} else if tail, ok = consumeEmulatorPath(tail, "-imageRoot", root); !ok {
			return "", false
		}
	}
	fields := strings.Fields(tail)
	port := ""
	seen := map[string]bool{}
	for index := 0; index < len(fields); {
		flag := fields[index]
		if seen[flag] {
			return "", false
		}
		seen[flag] = true
		switch flag {
		case "-noWindow":
			index++
		case "-hdcPort":
			if index+1 >= len(fields) {
				return "", false
			}
			value, ok := validEmulatorPort(fields[index+1])
			if !ok {
				return "", false
			}
			port = value
			index += 2
		case "-bootmode":
			if index+1 >= len(fields) {
				return "", false
			}
			if mode := fields[index+1]; mode != "coldboot" && mode != "snapshot" && mode != "reset" {
				return "", false
			}
			index += 2
		default:
			return "", false
		}
	}
	return port, true
}

func consumeEmulatorPath(args, flag, path string) (string, bool) {
	needle := " " + flag + " " + path + " "
	padded := " " + args + " "
	if strings.Count(padded, " "+flag+" ") != 1 {
		return "", false
	}
	before, after, found := strings.Cut(padded, needle)
	if !found {
		return "", false
	}
	return before + " " + after, true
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

func emulatorListenerPorts(raw []byte, pid string) ([]string, bool) {
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, false
	}
	owner, address, listener := "", "", false
	ports := []string{}
	seen := map[string]bool{}
	appendListener := func() {
		if !listener {
			return
		}
		value, ok := strings.CutPrefix(address, "127.0.0.1:")
		if !ok {
			return
		}
		port, ok := validEmulatorPort(value)
		if !ok || seen[port] {
			return
		}
		seen[port] = true
		ports = append(ports, port)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if len(line) < 2 {
			return nil, false
		}
		switch line[0] {
		case 'p':
			if owner != "" {
				return nil, false
			}
			owner = line[1:]
		case 'f':
			appendListener()
			address, listener = "", false
		case 'n':
			address = line[1:]
		case 'T':
			if line == "TST=LISTEN" {
				listener = true
			}
		}
	}
	appendListener()
	return ports, owner == pid
}

func emulatorListener(raw []byte, pid, port string) bool {
	ports, ok := emulatorListenerPorts(raw, pid)
	if !ok {
		return false
	}
	for _, value := range ports {
		if value == port {
			return true
		}
	}
	return false
}

func (p *Provider) ownedEmulatorListeners(ctx context.Context, pid, port string) ([]string, error) {
	args := []string{"-nP", "-a", "-p", pid}
	if port == "" {
		args = append(args, "-iTCP")
	} else {
		args = append(args, "-iTCP:"+port)
	}
	args = append(args, "-sTCP:LISTEN", "-FpnT")
	raw, err := providers.Run(ctx, providers.Command{Tool: p.socketTool, Args: args, Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	ports, ok := emulatorListenerPorts(raw, pid)
	if !ok {
		return nil, errors.New("HARMONY_SIMULATOR_LISTENER_UNCONFIRMED")
	}
	if port != "" {
		if len(ports) != 1 || ports[0] != port {
			return nil, errors.New("HARMONY_SIMULATOR_LISTENER_UNCONFIRMED")
		}
	}
	return ports, nil
}

type emulatorLiveInventory struct {
	instances   map[string]emulatorRuntime
	failures    []providers.DiscoveryFailure
	failedUUIDs map[string]bool
}

func (p *Provider) liveEmulatorInventory(ctx context.Context, listed []emulatorRuntime) (emulatorLiveInventory, error) {
	live := emulatorLiveInventory{
		instances:   map[string]emulatorRuntime{},
		failures:    []providers.DiscoveryFailure{},
		failedUUIDs: map[string]bool{},
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-axww", "-o", "uid=,pid=,args="}, Timeout: time.Second})
	if err != nil || len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return live, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_UNAVAILABLE")
	}
	identities := map[string]int{}
	for _, instance := range listed {
		identities[instance.UUID]++
	}
	ambiguous := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return live, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_INVALID")
		}
		uid, uidErr := strconv.Atoi(fields[0])
		pid, pidErr := strconv.Atoi(fields[1])
		if uidErr != nil || pidErr != nil || pid < 1 {
			return live, errors.New("HARMONY_SIMULATOR_PROCESS_INVENTORY_INVALID")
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
				live.failedUUIDs[instance.UUID] = true
				live.failures = append(live.failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PROCESS_UNCONFIRMED"})
				continue
			}
			listeners, err := p.ownedEmulatorListeners(ctx, fields[1], port)
			if err != nil || len(listeners) != 1 {
				live.failedUUIDs[instance.UUID] = true
				live.failures = append(live.failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PORT_UNCONFIRMED"})
				continue
			}
			after, err := p.emulatorProcess(ctx, fields[1])
			if err != nil || before != after {
				live.failedUUIDs[instance.UUID] = true
				live.failures = append(live.failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_PROCESS_UNCONFIRMED"})
				continue
			}
			port = listeners[0]
			target := "127.0.0.1:" + port
			if ambiguous[target] {
				live.failedUUIDs[instance.UUID] = true
				continue
			}
			if existing, exists := live.instances[target]; exists {
				delete(live.instances, target)
				ambiguous[target] = true
				live.failedUUIDs[existing.UUID] = true
				live.failedUUIDs[instance.UUID] = true
				live.failures = append(live.failures, providers.DiscoveryFailure{Kind: "simulator", DebugTarget: target, Code: "HARMONY_SIMULATOR_PORT_AMBIGUOUS"})
				continue
			}
			instance.Port = port
			instance.HostPID, instance.HostStart = pid, before
			live.instances[target] = instance
		}
	}
	return live, nil
}

func (p *Provider) liveEmulators(ctx context.Context, listed []emulatorRuntime) (map[string]emulatorRuntime, error) {
	live, err := p.liveEmulatorInventory(ctx, listed)
	if err != nil {
		return nil, err
	}
	if len(live.failures) != 0 {
		return live.instances, errors.New(live.failures[0].Code)
	}
	return live.instances, nil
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
	if text == "" {
		return report, nil, errors.New("HARMONY_HDC_INVENTORY_UNCONFIRMED")
	}
	seen := map[string]bool{}
	// providers.Run already strips the hdc client's own stdout warning lines.
	lines := strings.Split(text, "\n")
	if len(lines) == 1 {
		// The official client emits "[Empty]\r\thdc" when no targets exist.
		fields := strings.Fields(lines[0])
		if (len(fields) == 1 && fields[0] == "[Empty]") || (len(fields) == 2 && fields[0] == "[Empty]" && fields[1] == "hdc") {
			return report, local, nil
		}
	}
	for _, line := range lines {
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
