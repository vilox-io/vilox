package android

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

type nativeProcess struct{ uid, pid, name string }

func canonicalDecimal(value string, bits int, positive bool) bool {
	n, err := strconv.ParseUint(value, 10, bits)
	return err == nil && (!positive || n != 0) && strconv.FormatUint(n, 10) == value
}

// Numeric UID includes the Android user. NAME alone misses renamed processes
// and children in the same UID. Require the complete successful ps frame,
// including init, rather than interpreting empty/partial output as absence.
func nativeProcessInventory(ctx context.Context, transport *lifecycleTransport) ([]nativeProcess, error) {
	raw, err := transport.shell(ctx, []string{"ps", "-A", "-o", "UID,PID,NAME"})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("invalid Android process inventory")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "UID PID NAME" {
		return nil, errors.New("ANDROID_NATIVE_UID_INVENTORY_INVALID")
	}
	out := make([]nativeProcess, 0, len(lines)-1)
	seen, init := map[string]bool{}, false
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 3 || !canonicalDecimal(f[0], 32, false) || !canonicalDecimal(f[1], 32, true) || seen[f[1]] {
			return nil, errors.New("ANDROID_NATIVE_UID_INVENTORY_INVALID")
		}
		seen[f[1]] = true
		init = init || f[0] == "0" && f[1] == "1" && f[2] == "init"
		out = append(out, nativeProcess{f[0], f[1], strings.Join(f[2:], " ")})
	}
	if !init {
		return nil, errors.New("ANDROID_NATIVE_UID_INVENTORY_INCOMPLETE")
	}
	return out, nil
}
