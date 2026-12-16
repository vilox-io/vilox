package android

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

type adbTransport struct{ target, id, state string }

// Decode the official complete inventory once. Handles and endpoints describe
// the current ADB server only; callers still verify the selected hardware.
func adbInventory(raw []byte) ([]adbTransport, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || lines[0] != "List of devices attached" {
		return nil, errors.New("invalid adb devices output")
	}
	rows := []adbTransport{}
	ids, targets := map[string]bool{}, map[string]bool{}
	for _, line := range lines[1:] {
		fields := providers.ADBDeviceFields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 2 {
			return nil, errors.New("invalid adb devices output")
		}
		switch fields[1] {
		case "device", "offline", "unauthorized", "authorizing", "connecting", "bootloader", "recovery", "rescue", "sideload", "host":
		default:
			return nil, errors.New("invalid adb devices output")
		}
		id := ""
		for _, field := range fields[2:] {
			if !strings.HasPrefix(field, "transport_id:") {
				continue
			}
			value := strings.TrimPrefix(field, "transport_id:")
			number, err := strconv.ParseUint(value, 10, 64)
			if id != "" || err != nil || number == 0 || strconv.FormatUint(number, 10) != value {
				return nil, errors.New("invalid adb devices output")
			}
			id = value
		}
		if id == "" || ids[id] || targets[fields[0]] {
			return nil, errors.New("invalid adb devices output")
		}
		ids[id] = true
		if fields[0] == "" {
			continue
		}
		targets[fields[0]] = true
		rows = append(rows, adbTransport{target: fields[0], id: id, state: fields[1]})
	}
	return rows, nil
}

// currentTransportID resolves the target's present transport handle in one
// inventory snapshot. ADB transport ids are server-session handles: a USB
// reconnect or a wireless renegotiation replaces them while the target
// itself stays stable, so a previously observed id is never evidence. The
// target remains the only anchor; state is reported precisely because a
// lost, offline and unauthorized carrier are different operator actions.
func currentTransportID(inventory, target string) (string, error) {
	rows, err := adbInventory([]byte(inventory))
	if err != nil {
		return "", errors.New("ANDROID_ADB_INVENTORY_INVALID")
	}
	state := ""
	for _, row := range rows {
		if row.target == target {
			state = row.state
			if state == "device" {
				return row.id, nil
			}
		}
	}
	if state == "" {
		return "", errors.New("ANDROID_ADB_TRANSPORT_TARGET_LOST")
	}
	return "", fmt.Errorf("ANDROID_ADB_TRANSPORT_TARGET_UNAVAILABLE: %s", state)
}
