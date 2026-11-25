package harmony

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
)

// A replacement owns the dedicated package, not an orphan capture's owner or
// native Stop. The existing replacement transaction is its only effect owner.
func (p *Provider) PlanExecutorReplacement(ctx context.Context, r contracts.PreparationRecord, id string) (providers.ExecutorReplacementScope, error) {
	s := providers.ExecutorReplacementScope{Device: r.BaseDevice, PreparationID: r.PreparationID, ReplacementID: id, Hardware: r.BaseDevice.PlatformIdentityRef, PackageID: "dev.vilox.mobile", TransportID: r.BaseDevice.DebugTarget}
	if id == "" || r.BaseDevice.Platform != "harmony" || r.DeviceID != r.BaseDevice.DeviceID {
		return s, errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	if err := p.verifyDeviceIdentity(ctx, s.Device); err != nil {
		return s, err
	}
	facts, user, err := p.replacementInstalledIdentity(ctx, s.Device)
	if err != nil {
		return s, err
	}
	sdk, err := p.replacementSDKProcesses(ctx, s.Device, facts.UID)
	if err != nil {
		return s, err
	}
	processes, err := p.replacementPackageProcesses(ctx, s.Device, facts.UID)
	if err != nil {
		return s, err
	}
	if len(processes) == 0 && len(sdk) != 0 {
		return s, errors.New("HARMONY_REPLACEMENT_ABSENCE_UNCONFIRMED")
	}
	facts.SDKProcesses, facts.SDKInventoryComplete = sdk, true
	facts.PackageProcesses, facts.ProcessInventoryComplete = processes, true
	s.UserID, s.Harmony = user, &facts
	// This explicit package reset is qualified by current OS package/process
	// identity. It neither needs a live execution transport nor proves an old
	// capture's boot/source retirement.
	if err = p.verifyDeviceIdentity(ctx, s.Device); err != nil {
		return s, err
	}
	return s, nil
}

type harmonyInstalledIdentityObservation struct {
	Apps     []byte                                     `json:"apps,omitempty"`
	UserID   *string                                    `json:"userId,omitempty"`
	Bundle   []byte                                     `json:"bundle,omitempty"`
	Facts    *providers.HarmonyExecutorReplacementFacts `json:"facts,omitempty"`
	Complete bool                                       `json:"complete"`
}

func (p *Provider) replacementInstalledIdentity(ctx context.Context, d contracts.Device) (providers.HarmonyExecutorReplacementFacts, string, error) {
	observed, err := p.observeReplacementInstalledIdentity(ctx, d)
	if err != nil {
		return providers.HarmonyExecutorReplacementFacts{}, "", err
	}
	return *observed.Facts, *observed.UserID, nil
}
func (p *Provider) observeReplacementInstalledIdentity(ctx context.Context, d contracts.Device) (observed harmonyInstalledIdentityObservation, err error) {
	apps, err := p.shell(ctx, d, []string{"bm", "dump", "-a"})
	if err != nil {
		return observed, err
	}
	observed.Apps = apps
	user, _, err := replacementApps(apps)
	if err != nil {
		return observed, err
	}
	observed.UserID = &user
	raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", "dev.vilox.mobile"})
	if err != nil {
		return observed, err
	}
	observed.Bundle = raw
	const prefix = "dev.vilox.mobile:\n"
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, prefix) || len(raw) >= 4<<20 {
		return observed, errors.New("HARMONY_REPLACEMENT_BUNDLE_IDENTITY_UNCONFIRMED")
	}
	var bundle struct {
		AppID         string `json:"appId"`
		AppIdentifier string `json:"appIdentifier"`
		UID           int    `json:"uid"`
		UserInfo      []struct {
			UID            int    `json:"uid"`
			BundleName     string `json:"bundleName"`
			BundleUserInfo struct {
				UserID int `json:"userId"`
			} `json:"bundleUserInfo"`
		} `json:"userInfo"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(text, prefix)), &bundle) != nil || !strings.HasPrefix(bundle.AppID, "dev.vilox.mobile_") || bundle.AppIdentifier == "" || bundle.UID <= 0 || len(bundle.UserInfo) != 1 || bundle.UserInfo[0].BundleName != "dev.vilox.mobile" || bundle.UserInfo[0].UID != bundle.UID || strconv.Itoa(bundle.UserInfo[0].BundleUserInfo.UserID) != user {
		return observed, errors.New("HARMONY_REPLACEMENT_BUNDLE_IDENTITY_UNCONFIRMED")
	}
	observed.Facts = &providers.HarmonyExecutorReplacementFacts{AppID: bundle.AppID, AppIdentifier: bundle.AppIdentifier, UID: bundle.UID}
	observed.Complete = true
	return observed, nil
}
func replacementApps(raw []byte) (string, bool, error) {
	if len(raw) >= 4<<20 {
		return "", false, errors.New("HARMONY_APP_INVENTORY_UNCONFIRMED")
	}
	apps, err := parseApps(raw)
	if err != nil {
		return "", false, err
	}
	first := strings.Split(strings.TrimSpace(string(raw)), "\n")[0]
	user := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(first), "ID: "), ":")
	n, err := strconv.ParseUint(user, 10, 32)
	if err != nil || strconv.FormatUint(n, 10) != user {
		return "", false, errors.New("HARMONY_APP_ACCOUNT_UNCONFIRMED")
	}
	present := false
	for _, app := range apps {
		present = present || app.AppID == "dev.vilox.mobile"
	}
	return user, present, nil
}

type harmonySDKProcessesObservation struct {
	Inventory         []uiTestArguments                     `json:"inventory,omitempty"`
	InventoryComplete bool                                  `json:"inventoryComplete"`
	Processes         []providers.HarmonyExecutorSDKProcess `json:"processes,omitempty"`
	Complete          bool                                  `json:"complete"`
}

func (p *Provider) replacementSDKProcesses(ctx context.Context, d contracts.Device, uid int) ([]providers.HarmonyExecutorSDKProcess, error) {
	observed, err := p.observeReplacementSDKProcesses(ctx, d, uid)
	if err != nil {
		return nil, err
	}
	return observed.Processes, nil
}
func (p *Provider) observeReplacementSDKProcesses(ctx context.Context, d contracts.Device, uid int) (observed harmonySDKProcessesObservation, err error) {
	all, err := p.uiTestProcesses(ctx, d)
	if err != nil {
		return observed, err
	}
	observed.Inventory, observed.InventoryComplete = all, true
	observed.Processes = []providers.HarmonyExecutorSDKProcess{}
	for _, process := range all {
		if len(process.Args) != 3 || process.Args[1] != "start-daemon" {
			continue
		}
		token := strings.Split(process.Args[2], "@")
		if len(token) == 0 || token[0] != "dev.vilox.mobile" {
			continue
		}
		if len(token) != 4 || token[2] != strconv.Itoa(uid) {
			return observed, errors.New("HARMONY_REPLACEMENT_SDK_OWNER_UNCONFIRMED")
		}
		appPID, appErr := strconv.ParseUint(token[1], 10, 32)
		area, areaErr := strconv.ParseUint(token[3], 10, 8)
		if appErr != nil || appPID == 0 || strconv.FormatUint(appPID, 10) != token[1] || areaErr != nil || area > 4 || strconv.FormatUint(area, 10) != token[3] {
			return observed, errors.New("HARMONY_REPLACEMENT_SDK_OWNER_UNCONFIRMED")
		}
		identity, err := p.uiTestProcessIdentity(ctx, d, process.PID)
		if err != nil {
			return observed, err
		}
		observed.Processes = append(observed.Processes, providers.HarmonyExecutorSDKProcess{PID: process.PID, Start: identity.Start, Token: process.Args[2]})
	}
	sort.Slice(observed.Processes, func(i, j int) bool { return observed.Processes[i].PID < observed.Processes[j].PID })
	observed.Complete = true
	return observed, nil
}

// The complete official census establishes either exact current package
// processes or absence. Per-process UID and start identity must remain stable
// while qualifying each selected row; unreadable proc facts are uncertainty.
type harmonyPackageProcessObservation struct {
	PID          int     `json:"pid"`
	UID          int     `json:"uid"`
	Name         string  `json:"name"`
	Start        *string `json:"start,omitempty"`
	Status       []byte  `json:"status,omitempty"`
	ConfirmedUID *string `json:"confirmedUid,omitempty"`
	AfterStart   *string `json:"afterStart,omitempty"`
	Complete     bool    `json:"complete"`
}
type harmonyPackageProcessesObservation struct {
	Inventory         []byte                                    `json:"inventory,omitempty"`
	Rows              map[int]harmonyReplacementUIDProcess      `json:"rows,omitempty"`
	InventoryComplete bool                                      `json:"inventoryComplete"`
	Observations      []harmonyPackageProcessObservation        `json:"observations,omitempty"`
	Processes         []providers.HarmonyExecutorPackageProcess `json:"processes,omitempty"`
	Complete          bool                                      `json:"complete"`
}

func (p *Provider) replacementPackageProcesses(ctx context.Context, d contracts.Device, uid int) ([]providers.HarmonyExecutorPackageProcess, error) {
	observed, err := p.observeReplacementPackageProcesses(ctx, d, uid)
	if err != nil {
		return nil, err
	}
	return observed.Processes, nil
}
func (p *Provider) observeReplacementPackageProcesses(ctx context.Context, d contracts.Device, uid int) (observed harmonyPackageProcessesObservation, err error) {
	raw, err := p.shell(ctx, d, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil {
		return observed, err
	}
	observed.Inventory = raw
	rows, err := replacementUIDProcessTable(raw)
	if err != nil {
		return observed, err
	}
	observed.Rows, observed.InventoryComplete = rows, true
	observed.Processes = []providers.HarmonyExecutorPackageProcess{}
	for pid, row := range rows {
		ownedName := row.Name == "dev.vilox.mobile" || strings.HasPrefix(row.Name, "dev.vilox.mobile:")
		if ownedName && row.UID != uid {
			return observed, errors.New("HARMONY_REPLACEMENT_PROCESS_OWNER_CHANGED")
		}
		if row.UID != uid {
			continue
		}
		observed.Observations = append(observed.Observations, harmonyPackageProcessObservation{PID: pid, UID: row.UID, Name: row.Name})
		process := &observed.Observations[len(observed.Observations)-1]
		start, err := p.uiTestProcessStart(ctx, d, pid)
		if err != nil {
			return observed, err
		}
		process.Start = &start
		status, err := p.shell(ctx, d, []string{"cat", "/proc/" + strconv.Itoa(pid) + "/status"})
		if err != nil {
			return observed, err
		}
		process.Status = status
		actualUID, err := webview.ProcessUID(status)
		if err == nil {
			process.ConfirmedUID = &actualUID
		}
		if err != nil || actualUID != strconv.Itoa(row.UID) {
			return observed, errors.New("HARMONY_REPLACEMENT_PROCESS_OWNER_CHANGED")
		}
		after, err := p.uiTestProcessStart(ctx, d, pid)
		if err == nil {
			process.AfterStart = &after
		}
		if err != nil || after != start {
			return observed, errors.New("HARMONY_REPLACEMENT_PROCESS_OWNER_CHANGED")
		}
		process.Complete = true
		observed.Processes = append(observed.Processes, providers.HarmonyExecutorPackageProcess{PID: pid, UID: uid, Name: row.Name, Start: start})
	}
	sort.Slice(observed.Processes, func(i, j int) bool { return observed.Processes[i].PID < observed.Processes[j].PID })
	observed.Complete = true
	return observed, nil
}

// Keep the complete UID census in source evidence: a differently named child
// of the dedicated package UID is still an owned producer, not an absence.
type harmonyReplacementUIDProcess struct {
	UID  int
	Name string
}

func replacementUIDProcessTable(raw []byte) (map[int]harmonyReplacementUIDProcess, error) {
	failure := errors.New("HARMONY_REPLACEMENT_PROCESS_INVENTORY_UNCONFIRMED")
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, failure
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "PID UID NAME" || len(lines) < 2 {
		return nil, failure
	}
	rows := map[int]harmonyReplacementUIDProcess{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, failure
		}
		pid, pidErr := strconv.Atoi(fields[0])
		uid, uidErr := strconv.Atoi(fields[1])
		if _, exists := rows[pid]; exists || pidErr != nil || uidErr != nil || pid < 1 || uid < 0 || strconv.Itoa(pid) != fields[0] || strconv.Itoa(uid) != fields[1] {
			return nil, failure
		}
		rows[pid] = harmonyReplacementUIDProcess{UID: uid, Name: strings.Join(fields[2:], " ")}
	}
	return rows, nil
}

func harmonyReplacementHash(s providers.ExecutorReplacementScope) string {
	raw, _ := json.Marshal(s)
	return digest.Hash(raw)
}
func harmonyReplacementDirectory(s providers.ExecutorReplacementScope) string {
	return "/data/local/tmp/vilox-executor-replacement-" + harmonyReplacementHash(s)
}
func (p *Provider) replacementScope(ctx context.Context, s providers.ExecutorReplacementScope, installed bool) error {
	if s.Device.Platform != "harmony" || s.Hardware != s.Device.PlatformIdentityRef || s.PreparationID == "" || s.ReplacementID == "" || s.PackageID != "dev.vilox.mobile" || s.Harmony == nil || !s.Harmony.SDKInventoryComplete || !s.Harmony.ProcessInventoryComplete || s.Boot != "" || s.Harmony.UID <= 0 || s.UserID == "" {
		return errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	return p.replacementPackageScope(ctx, s, installed)
}

// Package OS retirement and explicit replacement share platform identity reads;
// replacement authorization remains exclusively in replacementScope.
func (p *Provider) replacementPackageScope(ctx context.Context, s providers.ExecutorReplacementScope, installed bool) error {
	if s.Device.Platform != "harmony" || s.Hardware != s.Device.PlatformIdentityRef || s.PreparationID == "" || s.PackageID != "dev.vilox.mobile" || s.Harmony == nil || !s.Harmony.SDKInventoryComplete || !s.Harmony.ProcessInventoryComplete || s.Boot != "" || s.Harmony.UID <= 0 || s.UserID == "" {
		return errors.New("EXECUTOR_PACKAGE_SCOPE_INVALID")
	}
	if err := p.verifyDeviceIdentity(ctx, s.Device); err != nil {
		return err
	}
	if installed {
		processes, err := p.replacementPackageProcesses(ctx, s.Device, s.Harmony.UID)
		if err != nil {
			return err
		}
		sdk, err := p.replacementSDKProcesses(ctx, s.Device, s.Harmony.UID)
		if err != nil {
			return err
		}
		if len(processes) != 0 {
			if !reflect.DeepEqual(processes, s.Harmony.PackageProcesses) || !reflect.DeepEqual(sdk, s.Harmony.SDKProcesses) {
				return errors.New("HARMONY_REPLACEMENT_SOURCE_IDENTITY_CHANGED")
			}
		} else if len(sdk) != 0 {
			return errors.New("HARMONY_REPLACEMENT_SOURCE_STILL_PRESENT")
		}
		facts, user, err := p.replacementInstalledIdentity(ctx, s.Device)
		if err != nil {
			return err
		}
		if user != s.UserID || facts.AppID != s.Harmony.AppID || facts.AppIdentifier != s.Harmony.AppIdentifier || facts.UID != s.Harmony.UID {
			return errors.New("HARMONY_REPLACEMENT_BUNDLE_IDENTITY_CHANGED")
		}
	}
	return nil
}

// Package retirement is proved by the owned UID, SDK and launcher census.
// Whole-device VPN status can belong to another App and is not this owner.
type harmonyReplacementSource struct {
	Processes       string                                `json:"processes"`
	UIDProcesses    string                                `json:"uidProcesses"`
	Apps            string                                `json:"apps"`
	SDK             []providers.HarmonyExecutorSDKProcess `json:"sdk"`
	SDKComplete     bool                                  `json:"sdkComplete"`
	LaunchersAbsent bool                                  `json:"launchersAbsent"`
}

func validateHarmonyReplacementSource(s providers.ExecutorReplacementScope, f harmonyReplacementSource, packageAbsent bool) error {
	if !f.LaunchersAbsent {
		return errors.New("HARMONY_REPLACEMENT_SOURCE_STILL_PRESENT")
	}
	return validateHarmonySourceInventory(s, f, packageAbsent)
}

func validateHarmonySourceInventory(s providers.ExecutorReplacementScope, f harmonyReplacementSource, packageAbsent bool) error {
	rows, err := completeProcessTable([]byte(f.Processes))
	if err != nil {
		return err
	}
	if nativeSourceAppPresent(rows) || !f.SDKComplete || len(f.SDK) != 0 {
		return errors.New("HARMONY_REPLACEMENT_SOURCE_STILL_PRESENT")
	}
	user, present, err := replacementApps([]byte(f.Apps))
	if err != nil {
		return err
	}
	if user != s.UserID || packageAbsent && present {
		return errors.New("HARMONY_REPLACEMENT_PACKAGE_ABSENCE_UNCONFIRMED")
	}
	owned, err := replacementUIDProcessTable([]byte(f.UIDProcesses))
	if err != nil {
		return err
	}
	for _, row := range owned {
		if row.UID == s.Harmony.UID || row.Name == s.PackageID || strings.HasPrefix(row.Name, s.PackageID+":") {
			return errors.New("HARMONY_REPLACEMENT_SOURCE_STILL_PRESENT")
		}
	}
	return nil
}
func (p *Provider) replacementSource(ctx context.Context, s providers.ExecutorReplacementScope) (harmonyReplacementSource, error) {
	return p.observeHarmonySource(ctx, s, func(rows map[int]string) (bool, error) {
		err := p.confirmNativeLaunchersAbsent(ctx, contracts.PreparationRecord{PreparationID: s.PreparationID}, s.Device, rows)
		return err == nil, err
	})
}

func (p *Provider) observeHarmonySource(ctx context.Context, s providers.ExecutorReplacementScope, checkLaunchers func(map[int]string) (bool, error)) (harmonyReplacementSource, error) {
	var f harmonyReplacementSource
	raw, err := p.shell(ctx, s.Device, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return f, err
	}
	f.Processes = string(raw)
	rows, err := completeProcessTable(raw)
	if err != nil {
		return f, err
	}
	f.LaunchersAbsent, err = checkLaunchers(rows)
	if err != nil {
		return f, err
	}
	raw, err = p.shell(ctx, s.Device, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil {
		return f, err
	}
	if _, err = replacementUIDProcessTable(raw); err != nil {
		return f, err
	}
	f.UIDProcesses = string(raw)
	raw, err = p.shell(ctx, s.Device, []string{"bm", "dump", "-a"})
	if err != nil {
		return f, err
	}
	f.Apps = string(raw)
	f.SDK, err = p.replacementSDKProcesses(ctx, s.Device, s.Harmony.UID)
	if err != nil {
		return f, err
	}
	f.SDKComplete = true
	return f, p.verifyDeviceIdentity(ctx, s.Device)
}

type harmonyReplacementCommand struct {
	Exit   int    `json:"exit"`
	Output []byte `json:"output"`
}

func (p *Provider) replacementCommand(ctx context.Context, s providers.ExecutorReplacementScope, name string) (harmonyReplacementCommand, error) {
	var command harmonyReplacementCommand
	dir := word(harmonyReplacementDirectory(s))
	// The atomic exit file is written only after the command output is closed.
	// Read its original bytes, bounded by the exact owner on both sides; HDC
	// shell diagnostics cannot be mistaken for a complete command receipt.
	script := "cat " + dir + "/owner && printf '\\n' && cat " + dir + "/" + name + ".exit && printf '\\n' && cat " + dir + "/" + name + ".out && printf '\\n' && cat " + dir + "/owner && printf '\\nVILOX_COMMAND_READ_COMPLETE\\n'"
	raw, err := p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err != nil {
		return command, err
	}
	owner := harmonyReplacementHash(s)
	prefix, suffix := []byte(owner+"\n"), []byte("\n"+owner+"\nVILOX_COMMAND_READ_COMPLETE\n")
	if len(raw) >= 4<<20 || len(raw) < len(prefix)+len(suffix) || !bytes.HasPrefix(raw, prefix) || !bytes.HasSuffix(raw, suffix) {
		return command, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
	}
	exit, output, ok := bytes.Cut(raw[len(prefix):len(raw)-len(suffix)], []byte("\n"))
	if !ok || len(exit) == 0 || len(exit) > 3 {
		return command, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
	}
	for _, c := range exit {
		if c < '0' || c > '9' {
			return command, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
		}
	}
	code, err := strconv.Atoi(string(exit))
	if err != nil || code > 255 {
		return command, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
	}
	command.Exit, command.Output = code, bytes.Clone(output)
	return command, nil
}

// These files belong to the original replacement operation. Send the bounded
// source observation through HDC's file transport; the remote receipt becomes
// visible only after its bytes and owner have both been confirmed.
func (p *Provider) writeReplacementReceipt(ctx context.Context, s providers.ExecutorReplacementScope, name string, body []byte) error {
	if len(body) == 0 || len(body) > 4<<20 {
		return errors.New("EXECUTOR_RETIREMENT_EVIDENCE_BUDGET")
	}
	if name != "source.json" && name != "failed.json" {
		return errors.New("EXECUTOR_RETIREMENT_RECEIPT_KIND_INVALID")
	}
	local, err := os.CreateTemp("", "vilox-harmony-retirement-*")
	if err != nil {
		return err
	}
	defer os.Remove(local.Name())
	_, writeErr := local.Write(body)
	if err = errors.Join(writeErr, local.Close()); err != nil {
		return err
	}
	dir := harmonyReplacementDirectory(s)
	incoming := dir + "/" + name + ".incoming"
	guard := "[ \"$(cat " + word(dir+"/owner") + ")\" = " + word(harmonyReplacementHash(s)) + " ] || exit 71\n"
	if err = p.verifyDeviceIdentity(ctx, s.Device); err != nil {
		return err
	}
	raw, err := p.shell(ctx, s.Device, []string{"sh", "-c", guard + "[ ! -e " + word(incoming) + " ] && printf 'VILOX_RECEIPT_READY\\n'"})
	if err != nil || string(raw) != "VILOX_RECEIPT_READY\n" {
		return errors.Join(errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED"), err)
	}
	if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", s.Device.DebugTarget, "file", "send", local.Name(), incoming}, Timeout: time.Minute}); err != nil {
		return err
	}
	script := guard + "actual=$(sha256sum " + word(incoming) + ") || exit 73\n" +
		"[ \"${actual%% *}\" = " + word(digest.Hash(body)) + " ] && mv " + word(incoming) + " " + word(dir+"/"+name) + " && printf 'VILOX_RECEIPT_SAVED\\n'"
	raw, err = p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err != nil || string(raw) != "VILOX_RECEIPT_SAVED\n" {
		return errors.Join(errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED"), err)
	}
	return nil
}

func (p *Provider) FenceExecutorUninstall(ctx context.Context, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	var noProof providers.ExecutorRetirement
	if err := p.replacementScope(ctx, s, false); err != nil {
		return noProof, err
	}
	stop, err := p.replacementCommand(ctx, s, "stop")
	if err != nil || stop.Exit != 0 {
		return noProof, errors.Join(errors.New("HARMONY_EXECUTOR_STOP_RECEIPT_REQUIRED"), err)
	}
	path := harmonyReplacementDirectory(s)
	owner := harmonyReplacementHash(s)
	gate := word(path + "/uninstall-dispatched")
	marker := word(path + "/uninstall-dispatched/retired-before-effect")
	// The original uninstall writer must mkdir this same gate before bm.
	// A gate already held by that writer is never touched. A gate held by
	// this observer can be read again after a lost acknowledgement.
	owned := "[ \"$(cat " + word(path+"/owner") + ")\" = " + word(owner) + " ] || exit 71\n"
	noCommand := "[ ! -e " + word(path+"/uninstall.out") + " ] && [ ! -e " + word(path+"/uninstall.exit.tmp") + " ] && [ ! -e " + word(path+"/uninstall.exit") + " ] || exit 74\n"
	script := "umask 077\n" + owned + noCommand + "if mkdir " + gate + " 2>/dev/null; then\n" +
		"  printf '%s' " + word(owner) + " > " + marker + " || exit 75\nfi\n" +
		"[ \"$(cat " + marker + ")\" = " + word(owner) + " ] || exit 76\n" + owned + noCommand +
		"printf 'VILOX_EXECUTOR_UNINSTALL_FENCED:%s\\n' " + word(owner)
	receipt, err := p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err != nil || string(receipt) != "VILOX_EXECUTOR_UNINSTALL_FENCED:"+owner+"\n" {
		return noProof, errors.Join(errors.New("HARMONY_EXECUTOR_UNINSTALL_FENCE_UNCONFIRMED"), err)
	}
	if err := p.verifyDeviceIdentity(ctx, s.Device); err != nil {
		return noProof, err
	}
	evidence, err := json.Marshal(struct {
		Scope string                    `json:"scope"`
		Stop  harmonyReplacementCommand `json:"stop"`
		Gate  string                    `json:"gateReceipt"`
	}{owner, stop, string(receipt)})
	if err != nil {
		return noProof, err
	}
	return providers.ExecutorRetirement{Terminal: true, ErrorCode: "HARMONY_EXECUTOR_UNINSTALL_NOT_DISPATCHED", Evidence: evidence}, nil
}
func (p *Provider) readReplacementReceipt(ctx context.Context, s providers.ExecutorReplacementScope, name string) ([]byte, error) {
	script := "[ \"$(cat " + word(harmonyReplacementDirectory(s)) + "/owner)\" = " + word(harmonyReplacementHash(s)) + " ] || exit 71\ncat " + word(harmonyReplacementDirectory(s)+"/"+name)
	raw, err := p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err == nil && len(raw) >= 4<<20 {
		err = errors.New("EXECUTOR_RETIREMENT_EVIDENCE_BUDGET")
	}
	return raw, err
}
func (p *Provider) RetireExecutor(ctx context.Context, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	if err := p.replacementScope(ctx, s, true); err != nil {
		return providers.ExecutorRetirement{}, providers.RejectApp(err)
	}
	dir := word(harmonyReplacementDirectory(s))
	owner := word(harmonyReplacementHash(s))
	// mkdir is the once-only stop dispatch gate. Even a lost reply cannot enter
	// this operation again; Authority routes an unknown transaction to Inspect.
	script := "umask 077\nmkdir " + dir + " || exit 72\nprintf '%s' " + owner + " > " + dir + "/owner\nprintf '{\"terminal\":false}\\n' > " + dir + "/failed.json\naa force-stop dev.vilox.mobile > " + dir + "/stop.out 2>&1\nprintf '%s' \"$?\" > " + dir + "/stop.exit.tmp\nmv " + dir + "/stop.exit.tmp " + dir + "/stop.exit\nprintf 'VILOX_EXECUTOR_STOP_RECORDED\\n'"
	raw, err := p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err != nil || string(raw) != "VILOX_EXECUTOR_STOP_RECORDED\n" {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED"), err)
	}
	stop, err := p.replacementCommand(ctx, s, "stop")
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	// CLI text is retained as evidence; exit plus owned OS facts decides outcome.
	if stop.Exit != 0 {
		return p.replacementFailure(ctx, s, "HARMONY_EXECUTOR_FORCE_STOP_FAILED", stop)
	}
	source, err := p.replacementSource(ctx, s)
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if err = validateHarmonyReplacementSource(s, source, false); err != nil {
		return p.replacementFailure(ctx, s, err.Error(), source)
	}
	if err = p.replacementScope(ctx, s, true); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	before, _ := json.Marshal(source)
	if err = p.writeReplacementReceipt(ctx, s, "source.json", before); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	// The second effect has its own retained dispatch fence and pre-source hash.
	script = "[ \"$(cat " + dir + "/owner)\" = " + owner + " ] || exit 73\nsource_hash=$(sha256sum " + dir + "/source.json) || exit 73\nread -r actual_hash source_path <<VILOX_SOURCE_HASH\n$source_hash\nVILOX_SOURCE_HASH\n[ \"$actual_hash\" = " + word(digest.Hash(before)) + " ] || exit 73\nmkdir " + dir + "/uninstall-dispatched || exit 74\nbm uninstall -n dev.vilox.mobile > " + dir + "/uninstall.out 2>&1\nprintf '%s' \"$?\" > " + dir + "/uninstall.exit.tmp\nmv " + dir + "/uninstall.exit.tmp " + dir + "/uninstall.exit\nprintf 'VILOX_EXECUTOR_UNINSTALL_RECORDED\\n'"
	raw, err = p.shell(ctx, s.Device, []string{"sh", "-c", script})
	if err != nil || string(raw) != "VILOX_EXECUTOR_UNINSTALL_RECORDED\n" {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED"), err)
	}
	return p.InspectExecutorRetirement(ctx, s)
}
func (p *Provider) replacementFailure(ctx context.Context, s providers.ExecutorReplacementScope, code string, facts any) (providers.ExecutorRetirement, error) {
	evidence, _ := json.Marshal(facts)
	result := providers.ExecutorRetirement{Terminal: true, ErrorCode: code, Evidence: evidence}
	raw, _ := json.Marshal(result)
	if err := p.writeReplacementReceipt(ctx, s, "failed.json", raw); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	return result, nil
}
func (p *Provider) InspectExecutorRetirement(ctx context.Context, s providers.ExecutorReplacementScope) (_ providers.ExecutorRetirement, resultErr error) {
	stage := "device_identity"
	defer func() {
		if resultErr != nil {
			// The operator still sees the original unknown transaction. Retain
			// the specific read that could not settle it, without logging output.
			slog.WarnContext(ctx, "Harmony executor retirement observation incomplete", "deviceId", s.Device.DeviceID,
				"replacementId", s.ReplacementID, "stage", stage, "cause", resultErr.Error())
		}
	}()
	if err := p.replacementScope(ctx, s, false); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	// A complete failed platform outcome remains that original outcome, even if
	// a later observation changes. A missing file is never a missing-effect proof.
	stage = "failure_receipt"
	failed, err := p.readReplacementReceipt(ctx, s, "failed.json")
	var failure providers.ExecutorRetirement
	if err != nil || contracts.DecodeJSON(failed, &failure) != nil {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED"), err)
	}
	if failure.Terminal {
		if failure.ErrorCode == "" {
			return providers.ExecutorRetirement{}, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
		}
		return failure, nil
	}
	stage = "stop_receipt"
	stop, err := p.replacementCommand(ctx, s, "stop")
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if stop.Exit != 0 {
		evidence, _ := json.Marshal(stop)
		return providers.ExecutorRetirement{Terminal: true, ErrorCode: "HARMONY_EXECUTOR_FORCE_STOP_FAILED", Evidence: evidence}, nil
	}
	stage = "original_source_receipt"
	raw, err := p.readReplacementReceipt(ctx, s, "source.json")
	var before harmonyReplacementSource
	if err != nil || contracts.DecodeJSON(raw, &before) != nil {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED"), err)
	}
	if err = validateHarmonyReplacementSource(s, before, false); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	stage = "uninstall_receipt"
	uninstall, err := p.replacementCommand(ctx, s, "uninstall")
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if uninstall.Exit != 0 {
		evidence, _ := json.Marshal(uninstall)
		return providers.ExecutorRetirement{Terminal: true, ErrorCode: "HARMONY_EXECUTOR_UNINSTALL_FAILED", Evidence: evidence}, nil
	}
	stage = "current_source_inventory"
	after, err := p.replacementSource(ctx, s)
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if err = validateHarmonyReplacementSource(s, after, true); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	evidence, _ := json.Marshal(struct {
		Scope           string
		Stop, Uninstall harmonyReplacementCommand
		Before, After   harmonyReplacementSource
	}{harmonyReplacementHash(s), stop, uninstall, before, after})
	if len(evidence) > 4<<20 {
		return providers.ExecutorRetirement{}, errors.New("EXECUTOR_RETIREMENT_EVIDENCE_BUDGET")
	}
	return providers.ExecutorRetirement{Terminal: true, Proof: fmt.Sprintf("harmony-executor-package-retired:%s", digest.Hash(evidence)), Evidence: evidence}, nil
}
