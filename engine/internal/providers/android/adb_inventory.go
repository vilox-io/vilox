package android

import (
	"errors"
	"strconv"
	"strings"
)

type adbTransport struct{ target, id, state string }

// Decode the official complete inventory once. Handles and endpoints describe
// the current ADB server only; callers still verify the selected hardware.
func adbInventory(raw []byte) ([]adbTransport, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || lines[0] != "List of devices attached" {
		return nil, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
	}
	rows := []adbTransport{}
	ids, targets := map[string]bool{}, map[string]bool{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 2 {
			return nil, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		switch fields[1] {
		case "device", "offline", "unauthorized", "authorizing", "connecting", "bootloader", "recovery", "rescue", "sideload", "host":
		default:
			return nil, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		id := ""
		for _, field := range fields[2:] {
			if !strings.HasPrefix(field, "transport_id:") {
				continue
			}
			value := strings.TrimPrefix(field, "transport_id:")
			number, err := strconv.ParseUint(value, 10, 64)
			if id != "" || err != nil || number == 0 || strconv.FormatUint(number, 10) != value {
				return nil, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
			}
			id = value
		}
		if id == "" || ids[id] || targets[fields[0]] {
			return nil, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		ids[id], targets[fields[0]] = true, true
		rows = append(rows, adbTransport{target: fields[0], id: id, state: fields[1]})
	}
	return rows, nil
}

func lifecycleTransportID(inventory, target string) (string, error) {
	rows, err := adbInventory([]byte(inventory))
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if row.target == target && row.state == "device" {
			return row.id, nil
		}
	}
	return "", errors.New("ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED")
}

func preparationTransportPresent(raw []byte, id string) (bool, error) {
	rows, err := adbInventory(raw)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.id == id {
			return true, nil
		}
	}
	return false, nil
}
