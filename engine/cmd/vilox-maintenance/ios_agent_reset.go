package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

const iosAgentResetBoundary = "Release the reviewed iPhone capture slot, Agent control slot and the matching device control binding after recorded Agent and Runner uninstalls. Keep the original capture, configuration lease, routes, closures, uncertain outcomes and evidence."

type iosAgentResetPlan struct {
	Operation         string                         `json:"operation"`
	RuntimeRoot       string                         `json:"runtimeRoot"`
	StoppedRuntimeID  string                         `json:"stoppedRuntimeId"`
	StoppedShutdownID string                         `json:"stoppedShutdownId"`
	InstanceSHA256    string                         `json:"instanceSha256"`
	Inventory         store.OfflineIOSAgentResetPlan `json:"inventory"`
	ResetBoundary     string                         `json:"resetBoundary"`
}

// The caller owns the existing bootstrap, engine and state Singleton locks and
// has verified a formal normal stop for these exact state/runtime roots.
func runIOSAgentReset(ctx context.Context, root, runtimeRoot string, stopped runtimecontrol.Instance, instanceRaw []byte, target store.OfflineIOSAgentResetTarget, agentRemovalPath, runnerRemovalPath, planPath, applyPath, receipt string) error {
	var removals []store.OfflineIOSAgentRemovalReceipt
	var err error
	if agentRemovalPath != "" || runnerRemovalPath != "" {
		if agentRemovalPath == "" || runnerRemovalPath == "" {
			return errors.New("both Agent removal receipts are required")
		}
		agentReceipt, receiptErr := readIOSAgentRemovalReceipt(agentRemovalPath, "dev.vilox.agent")
		if receiptErr != nil {
			return receiptErr
		}
		runnerReceipt, receiptErr := readIOSAgentRemovalReceipt(runnerRemovalPath, "dev.vilox.automation.xctrunner")
		if receiptErr != nil {
			return receiptErr
		}
		if agentReceipt.DeviceUDID != runnerReceipt.DeviceUDID || agentReceipt.CoreDeviceID != runnerReceipt.CoreDeviceID {
			return errors.New("Agent removal receipts target different devices")
		}
		removals = []store.OfflineIOSAgentRemovalReceipt{agentReceipt, runnerReceipt}
	}
	var exitProof store.OfflineIOSPacketTunnelExitProof
	if len(removals) != 0 {
		if err = verifyIOSAgentBundlesAbsent(ctx, removals[0].DeviceUDID, removals[0].CoreDeviceID); err != nil {
			return err
		}
		exitProof, err = verifyIOSPacketTunnelExited(ctx, removals[0].DeviceUDID, removals[0].CoreDeviceID)
		if err != nil {
			return err
		}
	}
	inventory, err := store.PlanOfflineIOSAgentResetWithRemoval(ctx, root, target, removals, exitProof)
	if err != nil {
		return err
	}
	if inventory.StoreID != stopped.StoreID {
		return errors.New("stopped instance store identity mismatch")
	}
	p := iosAgentResetPlan{store.OfflineIOSAgentResetScope, runtimeRoot, stopped.RuntimeID, stopped.ShutdownID, digest(instanceRaw), inventory, iosAgentResetBoundary}
	if planPath != "" {
		if err = writeNew(planPath, p); err != nil {
			return err
		}
		fmt.Printf("iOS Agent admission reset plan written; device=%s capture=%s revision=%d anchors=%d\n", target.DeviceID, inventory.CaptureID, target.Revision, len(inventory.Anchors))
		return nil
	}
	raw, err := os.ReadFile(applyPath)
	if err != nil {
		return err
	}
	var approved iosAgentResetPlan
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&approved) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("OFFLINE_IOS_AGENT_RESET_APPROVED_PLAN_INVALID")
	}
	if approved.Operation != p.Operation || approved.RuntimeRoot != p.RuntimeRoot ||
		approved.StoppedRuntimeID != p.StoppedRuntimeID || approved.StoppedShutdownID != p.StoppedShutdownID ||
		approved.InstanceSHA256 != p.InstanceSHA256 || approved.ResetBoundary != p.ResetBoundary ||
		!store.OfflineIOSAgentResetPlanMatches(approved.Inventory, p.Inventory) {
		return errors.New("reviewed iOS Agent admission reset plan no longer matches current stopped state")
	}
	if _, err = os.Lstat(receipt + ".completed.json"); !os.IsNotExist(err) {
		return errors.New("completed result receipt must not exist")
	}
	if err = writeNew(receipt, map[string]any{"state": "started", "scope": p.Operation, "planSha256": digest(raw), "resetBoundary": iosAgentResetBoundary, "target": target, "captureId": inventory.CaptureID, "uninstallReceiptIds": inventory.UninstallReceiptIDs, "packetTunnelExitProof": inventory.PacketTunnelExitProof, "remoteEffect": "original_unknown_preserved", "sourceClosurePerformed": false, "closureProofProduced": false}); err != nil {
		return err
	}
	if err = store.ApplyOfflineIOSAgentReset(ctx, approved.Inventory, exitProof); err != nil {
		return err
	}
	return writeNew(receipt+".completed.json", map[string]any{"state": "completed", "scope": p.Operation, "planSha256": digest(raw), "resetBoundary": iosAgentResetBoundary, "revokedAdmission": target, "captureId": inventory.CaptureID, "controlPreparationId": inventory.ControlPreparationID, "ownerRevisionAfter": target.Revision + 1, "uninstallReceiptIds": inventory.UninstallReceiptIDs, "removalReceipts": inventory.RemovalReceipts, "removalProof": inventory.RemovalProof, "packetTunnelExitProof": inventory.PacketTunnelExitProof, "preservedClosureId": inventory.PreservedClosureID, "remoteEffect": "original_unknown_preserved", "sourceClosurePerformed": false, "closureProofProduced": false})
}

func readIOSAgentRemovalReceipt(path, appID string) (store.OfflineIOSAgentRemovalReceipt, error) {
	path, err := filepath.Abs(path)
	if err != nil || filepath.Clean(path) != path {
		return store.OfflineIOSAgentRemovalReceipt{}, errors.New("Agent removal receipt path invalid")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return store.OfflineIOSAgentRemovalReceipt{}, err
	}
	sum := sha256.Sum256(raw)
	var value struct {
		Info struct {
			Arguments   []string `json:"arguments"`
			CommandType string   `json:"commandType"`
			JSONVersion int64    `json:"jsonVersion"`
			Outcome     string   `json:"outcome"`
		} `json:"info"`
		Result struct {
			DeviceIdentifier        string `json:"deviceIdentifier"`
			UninstalledApplications []struct {
				BundleID string `json:"bundleID"`
			} `json:"uninstalledApplications"`
		} `json:"result"`
	}
	if err = contracts.DecodeJSON(raw, &value); err != nil {
		return store.OfflineIOSAgentRemovalReceipt{}, errors.New("Agent removal receipt invalid")
	}
	deviceArg := -1
	appArg := ""
	for index := range value.Info.Arguments {
		switch value.Info.Arguments[index] {
		case "--device", "-d":
			if index+1 < len(value.Info.Arguments) {
				deviceArg = index + 1
			}
		}
	}
	if deviceArg >= 0 && deviceArg+1 < len(value.Info.Arguments) && !strings.HasPrefix(value.Info.Arguments[deviceArg+1], "-") {
		appArg = value.Info.Arguments[deviceArg+1]
	}
	if value.Info.Outcome != "success" || value.Info.CommandType != "devicectl.device.uninstall.app" || deviceArg < 0 || appArg != appID || value.Result.DeviceIdentifier == "" || len(value.Result.UninstalledApplications) != 1 || value.Result.UninstalledApplications[0].BundleID != appID {
		return store.OfflineIOSAgentRemovalReceipt{}, errors.New("Agent removal receipt invalid")
	}
	return store.OfflineIOSAgentRemovalReceipt{AppID: appID, Path: path, SHA256: hex.EncodeToString(sum[:]), CommandType: value.Info.CommandType, CoreDeviceID: value.Result.DeviceIdentifier, DeviceUDID: value.Info.Arguments[deviceArg], SchemaVersion: value.Info.JSONVersion}, nil
}

func verifyIOSAgentBundlesAbsent(ctx context.Context, deviceUDID, coreDeviceID string) error {
	var output struct {
		Info struct {
			Arguments   []string `json:"arguments"`
			CommandType string   `json:"commandType"`
			JSONVersion int64    `json:"jsonVersion"`
			Outcome     string   `json:"outcome"`
		} `json:"info"`
		Result struct {
			DeviceIdentifier string `json:"deviceIdentifier"`
			Apps             []struct {
				BundleIdentifier string `json:"bundleIdentifier"`
			} `json:"apps"`
		} `json:"result"`
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: "xcrun", Args: []string{"devicectl", "device", "info", "apps", "--device", deviceUDID, "--include-all-apps", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: time.Minute})
	if err != nil || contracts.DecodeJSON(raw, &output) != nil ||
		output.Info.Outcome != "success" ||
		output.Info.CommandType != "devicectl.device.info.apps" ||
		output.Info.JSONVersion < 1 ||
		output.Result.DeviceIdentifier != coreDeviceID ||
		output.Result.Apps == nil ||
		!devicectlArgumentValue(output.Info.Arguments, "--device", deviceUDID) ||
		!devicectlArgumentPresent(output.Info.Arguments, "--include-all-apps") {
		return errors.New("IOS_AGENT_REMOVAL_INVENTORY_UNCONFIRMED")
	}
	for _, app := range output.Result.Apps {
		if app.BundleIdentifier == "dev.vilox.agent" || app.BundleIdentifier == "dev.vilox.automation.xctrunner" {
			return errors.New("IOS_AGENT_REMOVAL_APP_STILL_INSTALLED")
		}
	}
	return nil
}

func verifyIOSPacketTunnelExited(ctx context.Context, deviceUDID, coreDeviceID string) (store.OfflineIOSPacketTunnelExitProof, error) {
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    "xcrun",
		Args:    []string{"devicectl", "device", "info", "processes", "--device", deviceUDID, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"},
		Timeout: time.Minute,
	})
	if err != nil {
		return store.OfflineIOSPacketTunnelExitProof{}, errors.New("IOS_PACKET_TUNNEL_PROCESS_INVENTORY_UNCONFIRMED")
	}
	var output struct {
		Info struct {
			Arguments   []string `json:"arguments"`
			CommandType string   `json:"commandType"`
			JSONVersion int64    `json:"jsonVersion"`
			Outcome     string   `json:"outcome"`
		} `json:"info"`
		Result struct {
			DeviceIdentifier string `json:"deviceIdentifier"`
			Processes        []struct {
				PID        int64  `json:"processIdentifier"`
				Executable string `json:"executable"`
			} `json:"runningProcesses"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &output) != nil ||
		output.Info.Outcome != "success" ||
		output.Info.CommandType != "devicectl.device.info.processes" ||
		output.Info.JSONVersion < 1 ||
		output.Result.DeviceIdentifier != coreDeviceID ||
		output.Result.Processes == nil || len(output.Result.Processes) == 0 ||
		!devicectlArgumentValue(output.Info.Arguments, "--device", deviceUDID) {
		return store.OfflineIOSPacketTunnelExitProof{}, errors.New("IOS_PACKET_TUNNEL_PROCESS_INVENTORY_UNCONFIRMED")
	}
	seen := map[int64]bool{}
	for _, process := range output.Result.Processes {
		if process.PID <= 0 || process.PID > 1<<31-1 || seen[process.PID] {
			return store.OfflineIOSPacketTunnelExitProof{}, errors.New("IOS_PACKET_TUNNEL_PROCESS_INVENTORY_UNCONFIRMED")
		}
		seen[process.PID] = true
		value, parseErr := url.Parse(process.Executable)
		if parseErr != nil || value.Scheme != "file" || value.Host != "" || value.User != nil ||
			value.RawQuery != "" || value.Fragment != "" || !filepath.IsAbs(value.Path) ||
			strings.ContainsAny(value.Path, "\\\x00\r\n") || filepath.Clean(value.Path) != strings.TrimSuffix(value.Path, "/") {
			return store.OfflineIOSPacketTunnelExitProof{}, errors.New("IOS_PACKET_TUNNEL_PROCESS_INVENTORY_UNCONFIRMED")
		}
		executable := filepath.ToSlash(filepath.Clean(value.Path))
		if strings.Contains(executable, "/ViloxAgent.app/") ||
			strings.Contains(executable, "/ViloxPacketTunnel.appex/") {
			return store.OfflineIOSPacketTunnelExitProof{}, errors.New("IOS_PACKET_TUNNEL_PROCESS_STILL_PRESENT")
		}
	}
	outputHash := sha256.Sum256(raw)
	return store.OfflineIOSPacketTunnelExitProof{
		CommandType:         output.Info.CommandType,
		DeviceUDID:          deviceUDID,
		CoreDeviceID:        coreDeviceID,
		SchemaVersion:       output.Info.JSONVersion,
		ProcessOutputBase64: base64.StdEncoding.EncodeToString(raw),
		ProcessOutputSHA256: hex.EncodeToString(outputHash[:]),
		AbsenceSHA256:       store.OfflineIOSPacketTunnelAbsenceSHA256(output.Info.CommandType, deviceUDID, coreDeviceID, true),
		ExtensionExited:     true,
		ObservedAt:          time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func devicectlArgumentPresent(arguments []string, name string) bool {
	for _, argument := range arguments {
		if argument == name {
			return true
		}
	}
	return false
}

func devicectlArgumentValue(arguments []string, name, value string) bool {
	found := false
	for index, argument := range arguments {
		matches := argument == name
		if name == "--device" {
			matches = argument == "--device" || argument == "-d"
		}
		if !matches {
			continue
		}
		if found || index+1 >= len(arguments) || arguments[index+1] != value {
			return false
		}
		found = true
	}
	return found
}
