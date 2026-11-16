package android

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var captureInterface = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
var captureVPNUser = regexp.MustCompile(`^  ([0-9]+): .*$`)
var captureNetwork = regexp.MustCompile(`^  NetworkAgentInfo\{network\{([0-9]+)\}.*$`)
var captureNetworkInterface = regexp.MustCompile(`\bInterfaceName: ([A-Za-z0-9_.-]+) `)
var captureNetworkUID = regexp.MustCompile(`\bOwnerUid: ([0-9]+)(?: |\])`)
var captureNetworkOwner = regexp.MustCompile(`\bOwnerUid: (-1|[0-9]+)(?: |\])`)
var captureNetworkTransports = regexp.MustCompile(`\bTransports: ([A-Z_]+(?:\|[A-Z_]+)*)(?: |\])`)

func sourceDump(raw []byte) bool {
	return len(raw) != 0 && len(raw) < 4<<20 && raw[len(raw)-1] == '\n'
}

// Only the exact user's complete VPN block is interpreted. A prepared package
// or consent record is not a running VPN, and NONE alone is not a TUN proof.
func captureVPNBlock(raw []byte, user string) (string, string, error) {
	if !sourceDump(raw) || !strings.HasPrefix(string(raw), "VPNs:\n") {
		return "", "", errors.New("ANDROID_CAPTURE_SOURCE_VPN_INVENTORY_UNCONFIRMED")
	}
	selected, found, count := false, false, 0
	var block strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		if match := captureVPNUser.FindStringSubmatch(line); match != nil {
			selected = match[1] == user
			if selected {
				count++
				found = true
			}
		}
		if selected {
			block.WriteString(line)
			block.WriteByte('\n')
		}
	}
	if !found || count != 1 {
		return "", "", errors.New("ANDROID_CAPTURE_SOURCE_VPN_USER_UNCONFIRMED")
	}
	types := []string{}
	for _, line := range strings.Split(block.String(), "\n") {
		if strings.HasPrefix(line, "    Active vpn type: ") {
			types = append(types, strings.TrimPrefix(line, "    Active vpn type: "))
		}
	}
	if len(types) != 1 || (types[0] != "-1" && types[0] != "0" && types[0] != "1" && types[0] != "2") {
		return "", "", errors.New("ANDROID_CAPTURE_SOURCE_VPN_STATE_UNCONFIRMED")
	}
	return types[0], block.String(), nil
}

// Restrict parsing to the live NetworkAgent inventory; historical requests and
// logs may retain old network/interface names after their actual retirement.
func captureNetworks(raw []byte) (map[string]string, error) {
	if !sourceDump(raw) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_UNCONFIRMED")
	}
	text := string(raw)
	start := strings.Index(text, "\nCurrent Networks:\n")
	if start < 0 || strings.Count(text, "\nCurrent Networks:\n") != 1 {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
	}
	section := text[start+len("\nCurrent Networks:\n"):]
	end := strings.Index(section, "\nNetwork Requests:\n")
	if end < 0 {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INCOMPLETE")
	}
	section = section[:end]
	// AOSP prints this separate top-level section between the live networks
	// and global requests. Its UID diagnostics are not NetworkAgent records.
	const uidSection = "\nStatus for known UIDs:\n"
	if strings.Count(section, uidSection) > 1 {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
	}
	if end := strings.Index(section, uidSection); end >= 0 {
		section = section[:end]
	}
	networks := map[string]string{}
	current := false
	for _, line := range strings.Split(section, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "  NetworkAgentInfo") {
			// dumpNetworks indents Nat464Xlat, per-agent requests and inactivity
			// timers beneath each complete two-space NetworkAgentInfo header.
			// These details may mention VPN requests without a live VPN agent.
			if current && strings.HasPrefix(line, "    ") && !strings.HasPrefix(strings.TrimSpace(line), "NetworkAgentInfo") {
				continue
			}
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
		}
		match := captureNetwork.FindStringSubmatch(line)
		if match == nil || !strings.HasSuffix(line, "}") || !canonicalDecimal(match[1], 32, true) || networks[match[1]] != "" {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
		}
		networks[match[1]] = line
		current = true
	}
	return networks, nil
}

func captureInterfaces(raw, counters []byte) (map[string]bool, error) {
	if !sourceDump(raw) || !sourceDump(counters) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_UNCONFIRMED")
	}
	interfaces := map[string]bool{}
	for _, name := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if !captureInterface.MatchString(name) || interfaces[name] {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INVALID")
		}
		interfaces[name] = true
	}
	lines := strings.Split(strings.TrimSuffix(string(counters), "\n"), "\n")
	if len(lines) < 3 || !strings.Contains(lines[0], "Inter-") || !strings.Contains(lines[0], "Receive") || !strings.Contains(lines[1], "face") {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INCOMPLETE")
	}
	seen := map[string]bool{}
	for _, line := range lines[2:] {
		name, values, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(values)
		if !ok || !interfaces[name] || seen[name] || len(fields) != 16 {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INVALID")
		}
		for _, field := range fields {
			if !canonicalDecimal(field, 64, false) {
				return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INVALID")
			}
		}
		seen[name] = true
	}
	if !interfaces["lo"] || len(seen) != len(interfaces) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INCOMPLETE")
	}
	return interfaces, nil
}

func sourceProcessBirth(raw []byte, pid string) (string, error) {
	line := strings.TrimSpace(string(raw))
	close := strings.LastIndex(line, ") ")
	if !strings.HasPrefix(line, pid+" (") || close < 0 {
		return "", errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BIRTH_UNCONFIRMED")
	}
	fields := strings.Fields(line[close+2:])
	if len(fields) < 20 || !canonicalDecimal(fields[19], 64, true) {
		return "", errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BIRTH_UNCONFIRMED")
	}
	return fields[19], nil
}

func (p *Provider) captureSourceTransport(ctx context.Context, r contracts.PreparationRecord, d contracts.Device, allowChangedBoot bool) (*lifecycleTransport, error) {
	t, err := p.verifyProcessCarrier(ctx, r, d)
	if err != nil {
		return nil, err
	}
	originalBoot := providers.BindingString(r, "androidNativeBootIdentity")
	if originalBoot == "" || originalBoot != d.BootIdentity {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_BOOT_CHANGED")
	}
	currentBoot, err := transportBoot(ctx, t)
	if err != nil {
		return nil, err
	}
	if currentBoot != originalBoot && !allowChangedBoot {
		return nil, errors.New("ANDROID_LIFECYCLE_BOOT_CHANGED_OR_UNCONFIRMED")
	}
	// Pin the actual carrier to the boot observed above. Public source
	// observers retain the strict original-generation guard; only retirement
	// may classify an explicitly different boot through read-only evidence.
	t.boot = currentBoot
	if err = t.verify(ctx); err != nil {
		return nil, err
	}
	if currentBoot == originalBoot {
		if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
			return nil, err
		}
		if err = p.verifyOwnedInstallation(ctx, r, t); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// A real reboot retires the original kernel execution generation. Use the
// existing already-exited evidence path before any diagnostics query could
// restart the App, and require the complete process binding from the original
// preparation rather than inventing a process identity on the new boot.
func (p *Provider) observeRebootedPreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, t *lifecycleTransport, intent nativeProcessOwner, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	if t.boot == intent.BootIdentity {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_BOOT_UNCHANGED")
	}
	// The source identity is immutable across UI control-session turnover.
	// Validate it through the capture-source owner, then retain its original
	// non-empty session separately as historical receipt evidence.
	identity, err := p.NetworkCaptureSourceIdentity(r)
	if err != nil {
		return receipt, err
	}
	var process nativeProcessIdentity
	raw, err := json.Marshal(r.BindingProof["androidNativeProcess"])
	if err != nil || contracts.DecodeJSON(raw, &process) != nil || process.SessionID == "" ||
		process.PreparationID != identity.PreparationID || process.DeviceID != identity.DeviceID ||
		process.PlatformIdentityRef != identity.Hardware || process.BootIdentity != identity.Boot ||
		process.UserID != identity.UserID || process.UID != identity.UID || process.PID != identity.PID ||
		process.StartTicks != identity.StartTicks || process.Endpoint != identity.Endpoint ||
		process.BootIdentity != intent.BootIdentity || process.UserID != intent.UserID {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BINDING_UNCONFIRMED"), err)
	}
	if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
		return receipt, err
	}
	if err = p.verifyOwnedInstallation(ctx, r, t); err != nil {
		return receipt, err
	}
	return p.observeAlreadyExitedCaptureSource(ctx, r, t, intent, process.PID, nil, &process, receipt)
}

func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, d contracts.Device, admit func() error) (providers.SourceTerminationReceipt, error) {
	receipt := providers.SourceTerminationReceipt{PreparationID: r.PreparationID, SourceResourceID: resource.ResourceID, DeviceID: r.DeviceID, PlatformIdentityRef: d.PlatformIdentityRef, BootIdentity: d.BootIdentity, BundleID: "dev.vilox.mobile", PlatformState: "unknown"}
	auth, ok := providers.SourceRetirementAuthorizationFrom(ctx)
	if !ok || !nativeLauncherClosed(r) || auth.PreparationID != r.PreparationID || auth.SourceResourceID != resource.ResourceID || auth.SessionID == "" || resource.Kind != "android_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != d.DeviceID || admit == nil {
		return receipt, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	t, err := p.captureSourceTransport(ctx, r, d, true)
	if err != nil {
		return receipt, err
	}
	var intent nativeProcessOwner
	if readNativeReceipt(p.nativeReceiptPath(r, "intent"), &intent) != nil || intent != nativeOwner(r) || intent.BootIdentity != d.BootIdentity {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_OWNER_UNCONFIRMED")
	}
	if t.boot != intent.BootIdentity {
		return p.observeRebootedPreparationCaptureSource(ctx, r, t, intent, receipt)
	}
	identity, err := p.NetworkCaptureSourceIdentity(r)
	if err != nil {
		return receipt, err
	}
	var original nativeProcessIdentity
	originalJSON, err := json.Marshal(r.BindingProof["androidNativeProcess"])
	if err != nil || contracts.DecodeJSON(originalJSON, &original) != nil || original.SessionID == "" || identity.Boot != t.boot || identity.UserID != intent.UserID {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BINDING_UNCONFIRMED"), err)
	}
	processes, err := nativeProcessInventory(ctx, t)
	if err != nil {
		return receipt, err
	}
	pidPresent := false
	for _, process := range processes {
		if process.pid == identity.PID {
			if process.uid != identity.UID || process.name != "dev.vilox.mobile" {
				return receipt, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CHANGED")
			}
			pidPresent = true
		}
	}
	if !pidPresent {
		return p.observeAlreadyExitedCaptureSource(ctx, r, t, intent, identity.PID, nil, &original, receipt)
	}
	if err = p.verifyNativeProcess(ctx, r, t, original); err != nil {
		return receipt, err
	}
	bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 0, providers.AllowedApps(r))
	bootstrap.CommandScript, err = appCommandPath(r)
	if err != nil {
		return receipt, err
	}
	if err = p.verifyConfiguration(ctx, t, intent.UserID, bootstrap); err != nil {
		return receipt, err
	}
	raw, err := t.shell(ctx, []string{"content", "query", "--user", intent.UserID, "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
	if err != nil {
		return receipt, err
	}
	match := nativeDiagnostic.FindStringSubmatch(strings.TrimSpace(string(raw)))
	if match == nil || match[1] != "listening" || match[2] != r.PreparationID || match[3] != "" || match[4] != identity.PID || "http://127.0.0.1:"+match[5] != identity.Endpoint {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_UNCONFIRMED")
	}
	diagnostic := string(raw)
	uid := identity.UID
	raw, err = t.shell(ctx, []string{"cat", "/proc/" + match[4] + "/stat"})
	if err != nil {
		return receipt, err
	}
	birth, err := sourceProcessBirth(raw, match[4])
	if err != nil || birth != identity.StartTicks {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CHANGED"), err)
	}
	facts := &providers.AndroidCaptureSourceFacts{Basis: "force_stopped", NetworkSessionID: auth.SessionID, UserID: intent.UserID, UID: uid, PID: match[4], ProcessStartTicks: birth, ArtifactHash: providers.Parameter(r, "artifactHash"), SignerSHA256: providers.Parameter(r, "artifactSignerSha256"), InventoryHashes: map[string]string{}}
	before := map[string]string{"originalProcess": string(originalJSON), "diagnostic": diagnostic, "processBirthBefore": string(raw)}
	canonicalProcesses := make([]map[string]string, 0, len(processes))
	for _, process := range processes {
		canonicalProcesses = append(canonicalProcesses, map[string]string{"uid": process.uid, "pid": process.pid, "name": process.name})
	}
	processJSON, err := json.Marshal(canonicalProcesses)
	if err != nil {
		return receipt, err
	}
	before["processesBefore"] = string(processJSON)
	vpn, err := t.shell(ctx, []string{"dumpsys", "vpn_management"})
	if err != nil {
		return receipt, err
	}
	typeID, block, err := captureVPNBlock(vpn, intent.UserID)
	session := "sessionId=Vilox · " + auth.SessionID + ","
	uidFact := "OwnerUid: " + uid + " "
	if err != nil || typeID != "1" && typeID != "-1" {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_VPN_OWNER_UNCONFIRMED"), err)
	}
	if typeID == "-1" {
		facts.VPNStateAtStop = "inactive_kernel_absent"
		if _, err = p.captureAbsentNetworkFrontier(ctx, t, facts, before, "Before"); err != nil {
			return receipt, err
		}
	} else {
		facts.VPNStateAtStop = "active_owned"
		if !strings.Contains(block, session) || !strings.Contains(block, uidFact) {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_VPN_OWNER_UNCONFIRMED")
		}
		connectivity, err := t.shell(ctx, []string{"dumpsys", "connectivity"})
		if err != nil {
			return receipt, err
		}
		networks, err := captureNetworks(connectivity)
		if err != nil {
			return receipt, err
		}
		for id, line := range networks {
			if !strings.Contains(line, session) {
				continue
			}
			ids := captureNetworkUID.FindAllStringSubmatch(line, -1)
			interfaces := captureNetworkInterface.FindAllStringSubmatch(line, -1)
			if facts.VPNNetworkID != "" || len(ids) != 1 || ids[0][1] != uid || len(interfaces) != 1 || !strings.Contains(line, "ni{VPN CONNECTED extra: VPN:dev.vilox.mobile}") {
				return receipt, errors.New("ANDROID_CAPTURE_SOURCE_VPN_NETWORK_AMBIGUOUS")
			}
			facts.VPNNetworkID, facts.VPNInterface = id, interfaces[0][1]
		}
		if facts.VPNNetworkID == "" {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_VPN_NETWORK_UNCONFIRMED")
		}
		names, err := t.shell(ctx, []string{"ls", "-1", "/sys/class/net"})
		if err != nil {
			return receipt, err
		}
		counters, err := t.shell(ctx, []string{"cat", "/proc/net/dev"})
		if err != nil {
			return receipt, err
		}
		interfaces, err := captureInterfaces(names, counters)
		if err != nil || !interfaces[facts.VPNInterface] {
			return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_TUN_UNCONFIRMED"), err)
		}
		before["vpnBefore"], before["connectivityBefore"] = string(vpn), string(connectivity)
		before["interfacesBefore"], before["interfaceCountersBefore"] = string(names), string(counters)
	}
	for key, value := range before {
		facts.InventoryHashes[key] = digest.Hash([]byte(value))
	}
	encoded, encodeErr := json.Marshal(before)
	if encodeErr != nil {
		return receipt, encodeErr
	}
	receipt.PlatformOutput = string(encoded)
	if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
		return receipt, err
	}
	raw, err = t.shell(ctx, []string{"cat", "/proc/" + facts.PID + "/stat"})
	if err != nil {
		return receipt, err
	}
	currentBirth, err := sourceProcessBirth(raw, facts.PID)
	if err != nil || currentBirth != facts.ProcessStartTicks {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CHANGED")
	}
	if err = ctx.Err(); err != nil {
		return receipt, err
	}
	if err = admit(); err != nil {
		return receipt, err
	}
	// Recheck birth identity inside the same shell transaction immediately
	// before the official package stop; no alternate process may inherit a PID.
	command := "line=$(cat /proc/" + facts.PID + `/stat) || exit 91; rest=${line##*) }; set -- $rest; [ "${20}" = ` + facts.ProcessStartTicks + ` ] || exit 92; am force-stop --user ` + facts.UserID + " dev.vilox.mobile"
	out, err := t.shell(ctx, []string{"sh", "-c", command})
	if err != nil || len(strings.TrimSpace(string(out))) != 0 {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_STOP_UNCONFIRMED"), err)
	}
	facts.StopAcknowledged = true
	receipt.Android, receipt.StopOutput = facts, string(out)
	return receipt, nil
}

func (p *Provider) ObservePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, d contracts.Device, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	f := receipt.Android
	auth, ok := providers.SourceRetirementAuthorizationFrom(ctx)
	if !ok || !nativeLauncherClosed(r) || f == nil || f.Basis != "force_stopped" || !f.StopAcknowledged || auth.SessionID != f.NetworkSessionID || receipt.PreparationID != r.PreparationID || receipt.SourceResourceID != resource.ResourceID || resource.Kind != "android_native_process" || resource.OwnerID != r.PreparationID || receipt.DeviceID != d.DeviceID || receipt.PlatformIdentityRef != d.PlatformIdentityRef || receipt.BootIdentity != d.BootIdentity || receipt.BundleID != "dev.vilox.mobile" || !canonicalDecimal(f.UID, 32, true) || !canonicalDecimal(f.PID, 32, true) || !canonicalDecimal(f.ProcessStartTicks, 64, true) {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
	}
	identity, err := p.NetworkCaptureSourceIdentity(r)
	if err != nil || f.ArtifactHash != identity.ArtifactHash || f.SignerSHA256 != identity.SignerHash || f.UserID != identity.UserID || f.UID != identity.UID || f.PID != identity.PID || f.ProcessStartTicks != identity.StartTicks || receipt.BootIdentity != identity.Boot || receipt.PlatformIdentityRef != identity.Hardware {
		return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID"), err)
	}
	switch f.VPNStateAtStop {
	case "active_owned":
		if !captureInterface.MatchString(f.VPNInterface) || !canonicalDecimal(f.VPNNetworkID, 32, true) || f.KernelTUNAbsent {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
		}
	case "inactive_kernel_absent":
		if f.VPNNetworkID != "" || f.VPNInterface != "" {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
		}
	default:
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
	}
	var observations map[string]string
	if json.Unmarshal([]byte(receipt.PlatformOutput), &observations) != nil || len(observations) == 0 || len(observations) != len(f.InventoryHashes) {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
	}
	for key, value := range observations {
		if f.InventoryHashes[key] != digest.Hash([]byte(value)) {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
		}
	}
	t, err := p.captureSourceTransport(ctx, r, d, false)
	if err != nil {
		return receipt, err
	}
	// Never query the package ContentProvider after force-stop: doing so may
	// launch a new process under the very UID whose absence is being proved.
	processes, err := nativeProcessInventory(ctx, t)
	if err != nil {
		return receipt, err
	}
	for _, process := range processes {
		if process.uid == f.UID || process.pid == f.PID {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_STILL_PRESENT")
		}
	}
	if f.VPNStateAtStop == "inactive_kernel_absent" {
		after, err := p.captureAbsentNetworkFrontier(ctx, t, f, observations, "After")
		if err != nil {
			return receipt, err
		}
		var before []string
		if json.Unmarshal([]byte(observations["networkFrontierBefore"]), &before) != nil || !slices.Equal(before, after) {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_FRONTIER_CHANGED")
		}
		f.KernelTUNAbsent = true
	} else {
		vpn, err := t.shell(ctx, []string{"dumpsys", "vpn_management"})
		if err != nil {
			return receipt, err
		}
		typeID, _, err := captureVPNBlock(vpn, f.UserID)
		if err != nil || typeID != "-1" {
			return receipt, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_VPN_NOT_DISCONNECTED"), err)
		}
		connectivity, err := t.shell(ctx, []string{"dumpsys", "connectivity"})
		if err != nil {
			return receipt, err
		}
		networks, err := captureNetworks(connectivity)
		if err != nil {
			return receipt, err
		}
		if networks[f.VPNNetworkID] != "" {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_STILL_PRESENT")
		}
		for _, line := range networks {
			for _, id := range captureNetworkUID.FindAllStringSubmatch(line, -1) {
				if id[1] == f.UID {
					return receipt, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_STILL_PRESENT")
				}
			}
		}
		names, err := t.shell(ctx, []string{"ls", "-1", "/sys/class/net"})
		if err != nil {
			return receipt, err
		}
		counters, err := t.shell(ctx, []string{"cat", "/proc/net/dev"})
		if err != nil {
			return receipt, err
		}
		interfaces, err := captureInterfaces(names, counters)
		if err != nil {
			return receipt, err
		}
		if interfaces[f.VPNInterface] {
			return receipt, errors.New("ANDROID_CAPTURE_SOURCE_TUN_STILL_PRESENT")
		}
		observations["vpnAfter"], observations["connectivityAfter"] = string(vpn), string(connectivity)
		observations["interfacesAfter"], observations["interfaceCountersAfter"] = string(names), string(counters)
	}
	if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
		return receipt, err
	}
	canonicalProcesses := make([]map[string]string, 0, len(processes))
	for _, process := range processes {
		canonicalProcesses = append(canonicalProcesses, map[string]string{"uid": process.uid, "pid": process.pid, "name": process.name})
	}
	processJSON, err := json.Marshal(canonicalProcesses)
	if err != nil {
		return receipt, err
	}
	observations["processesAfter"] = string(processJSON)
	for key, value := range observations {
		f.InventoryHashes[key] = digest.Hash([]byte(value))
	}
	// Source retirement remains independent of the unresolved native Stop.
	f.VPNDisconnected, f.NetworkAbsent, f.InterfaceAbsent = true, true, true
	receipt.ProcessExited, receipt.PlatformState, receipt.ObservedAt = true, "disconnected", store.Now()
	summary, err := json.Marshal(observations)
	if err != nil {
		return receipt, err
	}
	receipt.ProcessInventory, receipt.PlatformOutput = string(processJSON), string(summary)
	return receipt, nil
}

// An exited source needs no platform mutation. In particular, a diagnostics
// ContentProvider process is not the old instrumentation process. The stored
// PID is only used negatively: PID reuse remains unknown without a retained
// birth identity. The launcher's terminal binds its original UID, never its
// instrumentation completion (which may be false).
func (p *Provider) observeAlreadyExitedCaptureSource(ctx context.Context, r contracts.PreparationRecord, t *lifecycleTransport, intent nativeProcessOwner, pid string, diagnostic []byte, process *nativeProcessIdentity, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	var terminal nativeProcessTerminal
	if err := readNativeReceipt(p.nativeReceiptPath(r, "terminal"), &terminal); err != nil {
		return receipt, err
	}
	uid, uidErr := strconv.ParseUint(terminal.UID, 10, 32)
	user, userErr := strconv.ParseUint(intent.UserID, 10, 32)
	if terminal.Owner != intent || !terminal.HostExited || uidErr != nil || userErr != nil || !canonicalDecimal(terminal.UID, 32, true) || uid/100000 != user {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_OWNER_UNCONFIRMED")
	}
	if process != nil && (process.PreparationID != r.PreparationID || process.DeviceID != r.DeviceID ||
		process.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || process.BootIdentity != intent.BootIdentity ||
		process.UserID != intent.UserID || process.PID != pid || process.UID != terminal.UID ||
		process.SessionID == "" || process.Endpoint != providers.BindingString(r, "endpoint")) {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BINDING_UNCONFIRMED")
	}
	auth, ok := providers.SourceRetirementAuthorizationFrom(ctx)
	if !ok {
		return receipt, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	facts := &providers.AndroidCaptureSourceFacts{Basis: "already_exited", NetworkSessionID: auth.SessionID, UserID: intent.UserID, UID: terminal.UID, PID: pid, ArtifactHash: providers.Parameter(r, "artifactHash"), SignerSHA256: providers.Parameter(r, "artifactSignerSha256"), InventoryHashes: map[string]string{}}
	ownerJSON, err := json.Marshal(intent)
	if err != nil {
		return receipt, err
	}
	terminalJSON, err := json.Marshal(terminal)
	if err != nil {
		return receipt, err
	}
	observations := map[string]string{"diagnostic": string(diagnostic), "originalOwner": string(ownerJSON), "launcherTerminal": string(terminalJSON),
		"sourceBoot": intent.BootIdentity, "observedBoot": t.boot}
	if process != nil {
		processJSON, err := json.Marshal(process)
		if err != nil {
			return receipt, err
		}
		observations["originalProcess"] = string(processJSON)
	}
	requireUIDAbsent := t.boot != intent.BootIdentity
	before, err := p.captureAbsentSourceFrontier(ctx, t, facts, observations, "Before", requireUIDAbsent)
	if err != nil {
		return receipt, err
	}
	if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
		return receipt, err
	}
	if err = p.verifyOwnedInstallation(ctx, r, t); err != nil {
		return receipt, err
	}
	after, err := p.captureAbsentSourceFrontier(ctx, t, facts, observations, "After", requireUIDAbsent)
	if err != nil {
		return receipt, err
	}
	if !slices.Equal(before, after) {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_FRONTIER_CHANGED")
	}
	if err = p.verifyNativeReadScope(ctx, r, t); err != nil {
		return receipt, err
	}
	for key, value := range observations {
		facts.InventoryHashes[key] = digest.Hash([]byte(value))
	}
	facts.VPNDisconnected, facts.NetworkAbsent, facts.InterfaceAbsent, facts.KernelTUNAbsent = true, true, true, true
	receipt.Android, receipt.ProcessExited, receipt.PlatformState, receipt.ObservedAt = facts, true, "disconnected", store.Now()
	receipt.ProcessInventory = observations["processesAfter"]
	encoded, err := json.Marshal(observations)
	if err != nil {
		return receipt, err
	}
	receipt.PlatformOutput = string(encoded)
	return receipt, nil
}

// A finite pair of complete OS inventories bounds this observation. No idle
// delay or local EOF stands in for a kernel interface or process absence.
func (p *Provider) captureAbsentSourceFrontier(ctx context.Context, t *lifecycleTransport, facts *providers.AndroidCaptureSourceFacts, observations map[string]string, phase string, requireUIDAbsent bool) ([]string, error) {
	processes, err := nativeProcessInventory(ctx, t)
	if err != nil {
		return nil, err
	}
	canonical := make([]map[string]string, 0, len(processes))
	for _, process := range processes {
		if process.pid == facts.PID {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CHANGED")
		}
		// A same-boot diagnostics query may start a new process under the
		// original UID. UID absence is extra evidence only for a changed boot.
		if requireUIDAbsent && process.uid == facts.UID {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_STILL_PRESENT")
		}
		canonical = append(canonical, map[string]string{"uid": process.uid, "pid": process.pid, "name": process.name})
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return nil, err
	}
	observations["processes"+phase] = string(encoded)
	return p.captureAbsentNetworkFrontier(ctx, t, facts, observations, phase)
}

// The process can be present before an owned stop or absent after it; network
// and kernel interface absence has the same complete OS evidence in both cases.
func (p *Provider) captureAbsentNetworkFrontier(ctx context.Context, t *lifecycleTransport, facts *providers.AndroidCaptureSourceFacts, observations map[string]string, phase string) ([]string, error) {
	vpn, err := t.shell(ctx, []string{"dumpsys", "vpn_management"})
	if err != nil {
		return nil, err
	}
	typeID, _, err := captureVPNBlock(vpn, facts.UserID)
	if err != nil || typeID != "-1" {
		return nil, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_VPN_NOT_DISCONNECTED"), err)
	}
	users := map[string]bool{}
	for _, line := range strings.Split(string(vpn), "\n") {
		if match := captureVPNUser.FindStringSubmatch(line); match != nil {
			if !canonicalDecimal(match[1], 32, false) || users[match[1]] {
				return nil, errors.New("ANDROID_CAPTURE_SOURCE_VPN_INVENTORY_UNCONFIRMED")
			}
			users[match[1]] = true
			active, _, err := captureVPNBlock(vpn, match[1])
			if err != nil || active != "-1" {
				return nil, errors.Join(errors.New("ANDROID_CAPTURE_SOURCE_VPN_NOT_DISCONNECTED"), err)
			}
		}
	}
	connectivity, err := t.shell(ctx, []string{"dumpsys", "connectivity"})
	if err != nil {
		return nil, err
	}
	networks, err := captureNetworks(connectivity)
	if err != nil {
		return nil, err
	}
	for _, line := range networks {
		// With no retained pre-exit network ID, require complete absence of
		// live VPN agents rather than inventing an original network identity.
		if strings.Contains(line, "ni{VPN") {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_STILL_PRESENT")
		}
		start, end := strings.Index(line, " nc{["), strings.LastIndex(line, "]}")
		if start < 0 || end <= start || strings.Count(line, " nc{") != 1 {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
		}
		capabilities := line[start+len(" nc{") : end+1]
		transports := captureNetworkTransports.FindAllStringSubmatch(capabilities, -1)
		owners := captureNetworkOwner.FindAllStringSubmatch(capabilities, -1)
		// NetworkCapabilities.toString omits OwnerUid for INVALID_UID and
		// Transports for an empty transport mask. Preserve absence, not a
		// manufactured UID/transport value; present fields must parse uniquely.
		if len(transports) > 1 || len(owners) > 1 || strings.Count(capabilities, "Transports:") != len(transports) || strings.Count(capabilities, "OwnerUid:") != len(owners) {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
		}
		if len(owners) == 1 {
			if owners[0][1] != "-1" && !canonicalDecimal(owners[0][1], 32, false) {
				return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_INVENTORY_INVALID")
			}
			if owners[0][1] == facts.UID {
				return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_STILL_PRESENT")
			}
		}
		if len(transports) == 1 {
			for _, transport := range strings.Split(transports[0][1], "|") {
				if transport == "VPN" {
					return nil, errors.New("ANDROID_CAPTURE_SOURCE_NETWORK_STILL_PRESENT")
				}
			}
		}
	}
	names, err := t.shell(ctx, []string{"ls", "-1", "/sys/class/net"})
	if err != nil {
		return nil, err
	}
	counters, err := t.shell(ctx, []string{"cat", "/proc/net/dev"})
	if err != nil {
		return nil, err
	}
	interfaces, err := captureInterfaces(names, counters)
	if err != nil {
		return nil, err
	}
	ordered := make([]string, 0, len(interfaces))
	for name := range interfaces {
		ordered = append(ordered, name)
	}
	slices.Sort(ordered)
	frontier := make([]string, 0, len(ordered))
	for _, name := range ordered {
		attributes, err := t.shell(ctx, []string{"ls", "-1", "/sys/class/net/" + name})
		if err != nil {
			return nil, err
		}
		if !sourceDump(attributes) {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INCOMPLETE")
		}
		seen := map[string]bool{}
		for _, attribute := range strings.Split(strings.TrimSuffix(string(attributes), "\n"), "\n") {
			if !captureInterface.MatchString(attribute) || seen[attribute] {
				return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INVALID")
			}
			seen[attribute] = true
		}
		// TUN's registered sysfs attribute group contains tun_flags. This
		// checks directory entries, not unreadable type values or name guesses.
		if seen["tun_flags"] {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_TUN_STILL_PRESENT")
		}
		if !seen["type"] || !seen["ifindex"] || !seen["flags"] {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INCOMPLETE")
		}
		observations["interfaceAttributes"+phase+":"+name] = string(attributes)
		index, err := t.shell(ctx, []string{"cat", "/sys/class/net/" + name + "/ifindex"})
		if err != nil {
			return nil, err
		}
		if !sourceDump(index) || !canonicalDecimal(strings.TrimSuffix(string(index), "\n"), 32, true) {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_INVENTORY_INVALID")
		}
		observations["interfaceIndex"+phase+":"+name] = string(index)
		frontier = append(frontier, name+":"+strings.TrimSuffix(string(index), "\n"))
	}
	finalNames, err := t.shell(ctx, []string{"ls", "-1", "/sys/class/net"})
	if err != nil {
		return nil, err
	}
	if string(finalNames) != string(names) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_FRONTIER_CHANGED")
	}
	for _, name := range ordered {
		index, err := t.shell(ctx, []string{"cat", "/sys/class/net/" + name + "/ifindex"})
		if err != nil {
			return nil, err
		}
		if string(index) != observations["interfaceIndex"+phase+":"+name] {
			return nil, errors.New("ANDROID_CAPTURE_SOURCE_INTERFACE_FRONTIER_CHANGED")
		}
	}
	encoded, err := json.Marshal(frontier)
	if err != nil {
		return nil, err
	}
	observations["networkFrontier"+phase] = string(encoded)
	observations["vpn"+phase], observations["connectivity"+phase] = string(vpn), string(connectivity)
	observations["interfaces"+phase], observations["interfaceCounters"+phase] = string(names), string(counters)
	return frontier, nil
}
