package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Source contracts:
// https://github.com/openharmony/window_window_manager/blob/master/interfaces/innerkits/wm/wm_common.h
// https://github.com/openharmony/window_window_manager/blob/master/window_scene/session_manager/src/scene_session_manager.cpp
// DumpSessionInfo emits ZOrd=-1 for sessions which are not visible/foreground.
// WINDOW_TYPE_INPUT_METHOD_FLOAT is 2105. Names and packages are not evidence.
const inputMethodFloatWindowType = uint64(2105)

// Each side of the native capture has its own budget. These optional probes
// must neither shorten the native capture deadline nor retry an uncertain read.
const keyboardMetadataProbeBudget = 3 * time.Second

var errKeyboardSourceChanged = errors.New("HARMONY_KEYBOARD_SOURCE_CHANGED")

var windowTableHeader = regexp.MustCompile(`^WindowName\s+DisplayId\s+Pid\s+WinId\s+Type\s+Mode\s+Flag\s+ZOrd\s+Orientation\s+\[\s*x\s+y\s+w\s+h\s*\](?:\s+\[\s*OffsetX\s+OffsetY\s*\]\s+\[\s*ScaleX\s+ScaleY\s+PivotX\s+PivotY\s*\])?$`)
var windowNumber = `[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?`

// WMS emits each transform as a left-aligned, exactly eight-byte field.
// GetFloatWidth truncates longer values to that width. Adjacent full-width
// values therefore have no separating whitespace (for example 0.6253970.624632).
// Decode the actual columns instead of guessing a numeric split.
var windowTransforms = `\s+\[ ([^\[\]\r\n]{16})\]\s+\[ ([^\[\]\r\n]{32})\]`
var windowFloatField = regexp.MustCompile(`^` + windowNumber + `$`)
var windowTableRow = regexp.MustCompile(`^.+?\s+([0-9]+)\s+([0-9]+)\s+([0-9]+)\s+([0-9]+)\s+([0-9]+)\s+([0-9]+)\s+(-?[0-9]+)\s+([0-9]+)\s+\[\s*(-?[0-9]+)\s+(-?[0-9]+)\s+([0-9]+)\s+([0-9]+)\s*\](` + windowTransforms + `)?$`)
var windowFocus = regexp.MustCompile(`^Focus window:\s*(-?[0-9]+)\s*$`)
var windowTotal = regexp.MustCompile(`^Total window num:\s*([0-9]+)\s*$`)
var windowHighlighted = regexp.MustCompile(`^Highlighted windows:\s*(?:-?[0-9]+(?:,\s*-?[0-9]+)*)?\s*$`)
var windowDisplayFocus = regexp.MustCompile(`^DisplayId:\s*[0-9]+\s+WindowId:\s*-?[0-9]+\s*$`)
var windowSingleHand = regexp.MustCompile(`^SingleHand:\s*X\[` + windowNumber + `\]\s+Y\[` + windowNumber + `\]\s+scale\[` + windowNumber + `\]\s*$`)
var windowDumpError = regexp.MustCompile(`(?i)^(?:error(?:\s|:)|\[fail\]|permission denied|.*(?:timed out|dump failed|dump truncated))`)

// The entire official table must be complete. Total counts the whole session
// map, but null and inactive non-system sessions may be omitted from rows.
func keyboardStateFromWindowDump(output []byte) (bool, error) {
	invalid := func() (bool, error) { return false, errors.New("HARMONY_WINDOW_INVENTORY_UNCONFIRMED") }
	if len(output) == 0 || strings.ContainsRune(string(output), '\x00') {
		return invalid()
	}
	lines := strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n")
	header, focus, total, highlighted := -1, -1, -1, -1
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if windowDumpError.MatchString(line) {
			return invalid()
		}
		switch {
		case strings.HasPrefix(line, "WindowName"):
			if header >= 0 || !windowTableHeader.MatchString(line) {
				return invalid()
			}
			header = i
		case strings.HasPrefix(line, "Focus window:"):
			if focus >= 0 || !windowFocus.MatchString(line) {
				return invalid()
			}
			focus = i
		case strings.HasPrefix(line, "Total window num:"):
			if total >= 0 || !windowTotal.MatchString(line) {
				return invalid()
			}
			total = i
		case strings.HasPrefix(line, "Highlighted windows:"):
			if highlighted >= 0 || !windowHighlighted.MatchString(line) {
				return invalid()
			}
			highlighted = i
		}
	}
	if header < 0 || focus <= header || total <= focus || highlighted <= total {
		return invalid()
	}
	if _, err := strconv.ParseInt(windowFocus.FindStringSubmatch(strings.TrimSpace(lines[focus]))[1], 10, 32); err != nil {
		return invalid()
	}
	withTransforms := strings.Contains(lines[header], "OffsetX")
	ids, rowCount, visible := map[uint64]bool{}, uint64(0), false
	for _, raw := range lines[header+1 : focus] {
		line := strings.TrimSpace(raw)
		if line == "" || strings.Trim(line, "-") == "" {
			continue
		}
		row := windowTableRow.FindStringSubmatch(line)
		if row == nil || (row[13] != "") != withTransforms {
			return invalid()
		}
		if withTransforms && (!windowFloatColumns(row[14], 2) || !windowFloatColumns(row[15], 4)) {
			return invalid()
		}
		values := make([]uint64, 12)
		for _, column := range []int{1, 2, 3, 4, 5, 6, 8, 11, 12} {
			bits := 32
			if column == 1 {
				bits = 64
			} // Official DisplayId is uint64_t.
			value, err := strconv.ParseUint(row[column], 10, bits)
			if err != nil {
				return invalid()
			}
			values[column-1] = value
		}
		for _, column := range []int{9, 10} {
			if _, err := strconv.ParseInt(row[column], 10, 32); err != nil {
				return invalid()
			}
		}
		zOrder, err := strconv.ParseInt(row[7], 10, 32)
		if err != nil || zOrder < -1 || ids[values[2]] {
			return invalid()
		}
		ids[values[2]] = true
		rowCount++
		// Native captures and input address display 0. An IME on another
		// display cannot establish this capture's keyboard state.
		if values[0] == 0 && values[3] == inputMethodFloatWindowType && zOrder >= 0 && values[10] > 0 && values[11] > 0 {
			visible = true
		}
	}
	count, err := strconv.ParseUint(windowTotal.FindStringSubmatch(strings.TrimSpace(lines[total]))[1], 10, 64)
	if err != nil || rowCount == 0 || count < rowCount {
		return invalid()
	}
	allFocus, singleHand := false, false
	for _, raw := range lines[focus+1 : total] {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
		case line == "All Focus window:" && !allFocus:
			allFocus = true
		case allFocus && windowDisplayFocus.MatchString(line):
		case !singleHand && windowSingleHand.MatchString(line):
			singleHand = true
		default:
			return invalid()
		}
	}
	for _, raw := range append(append([]string{}, lines[total+1:highlighted]...), lines[highlighted+1:]...) {
		line := strings.TrimSpace(raw)
		if line != "" && strings.Trim(line, "-") != "" {
			return invalid()
		}
	}
	return visible, nil
}

// Keyboard metadata belongs to the live hardware and native connection. A
// recorded kernel boot ID strengthens that proof when available; devices which
// cannot expose one still have to prove the exact hardware and native identity.
// Hello reads the live journal identity and epoch without transferring historical
// receipts. This read proof neither settles inputs nor substitutes for recovery.
func (p *Provider) verifyKeyboardIdentity(ctx context.Context, d contracts.Device) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || !hardwareUDID.MatchString(expected) {
		return errors.New("HARMONY_CANONICAL_DEVICE_REQUIRED")
	}
	observed, err := p.hardwareIdentity(ctx, d)
	if err != nil {
		return err
	}
	if observed != expected {
		return errKeyboardSourceChanged
	}
	if d.BootIdentity != "" {
		out, err := p.shell(ctx, d, []string{"cat", "/proc/sys/kernel/random/boot_id"})
		boot := strings.ToLower(strings.TrimSpace(string(out)))
		if err != nil || !bootUUID.MatchString(boot) {
			return errors.New("HARMONY_BOOT_IDENTITY_UNCONFIRMED")
		}
		if boot != d.BootIdentity {
			return errKeyboardSourceChanged
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.PlatformProvider.ProbeControl(ctx, d); err != nil {
		if errors.Is(err, providers.ErrNativeControlIdentityChanged) {
			return errors.Join(errKeyboardSourceChanged, err)
		}
		return errors.New("HARMONY_KEYBOARD_NATIVE_IDENTITY_UNCONFIRMED")
	}
	return nil
}

type keyboardInventory struct {
	visible bool
	// Compare the complete supported table and footer, not only the projected
	// boolean. A focus/window/geometry change may retain the same visible bit.
	complete string
}

func (p *Provider) readKeyboardInventory(ctx context.Context, d contracts.Device) (*keyboardInventory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out, err := p.shell(ctx, d, []string{"hidumper", "-s", "WindowManagerService", "-a", "-a"})
	if err != nil {
		return nil, errors.New("HARMONY_KEYBOARD_WINDOW_INVENTORY_UNAVAILABLE")
	}
	visible, err := keyboardStateFromWindowDump(out)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimSpace(line)
	}
	return &keyboardInventory{visible: visible, complete: strings.TrimSpace(strings.Join(lines, "\n"))}, nil
}

// Complete WM inventories bracket this one native capture. They describe the
// existing supported WM scope; equality does not establish cross-display or
// atomic screenshot ownership. Missing metadata stays unknown, but positively
// observed source changes invalidate the capture rather than becoming unknown.
func (p *Provider) keyboardCaptureStart(ctx context.Context, d contracts.Device) (*keyboardInventory, error) {
	probe, cancel := context.WithTimeout(ctx, keyboardMetadataProbeBudget)
	defer cancel()
	if err := p.verifyKeyboardIdentity(probe, d); err != nil {
		return nil, err
	}
	return p.readKeyboardInventory(probe, d)
}

func (p *Provider) keyboardCaptureEnd(ctx context.Context, d contracts.Device, before *keyboardInventory, beforeErr error) (*bool, error) {
	after, afterErr := func() (*keyboardInventory, error) {
		probe, cancel := context.WithTimeout(ctx, keyboardMetadataProbeBudget)
		defer cancel()
		inventory, readErr := p.readKeyboardInventory(probe, d)
		if err := probe.Err(); err != nil {
			return nil, err
		}
		if err := p.verifyKeyboardIdentity(probe, d); err != nil {
			return nil, err
		}
		return inventory, readErr
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if errors.Is(afterErr, errKeyboardSourceChanged) {
		return nil, afterErr
	}
	if beforeErr == nil && afterErr == nil {
		if before.complete != after.complete {
			return nil, providers.ObservationCaptureChanged(errors.New("HARMONY_KEYBOARD_WINDOW_CHANGED"))
		}
		visible := before.visible
		return &visible, nil
	}
	slog.Warn("Harmony keyboard metadata unavailable", "deviceId", d.DeviceID, "beforeError", beforeErr, "afterError", afterErr)
	return nil, nil
}

func (p *Provider) Observe(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	before, beforeErr := p.keyboardCaptureStart(ctx, d)
	if err := ctx.Err(); err != nil {
		return providers.RawObservation{}, err
	}
	if errors.Is(beforeErr, errKeyboardSourceChanged) {
		return providers.RawObservation{}, beforeErr
	}
	observation, err := p.PlatformProvider.Observe(ctx, d)
	if err != nil {
		return observation, err
	}
	observation.KeyboardVisible = nil
	if err := ctx.Err(); err != nil {
		return observation, err
	}
	if observation.ProviderInstance != d.ProviderInstance || observation.Epoch != d.Epoch {
		return observation, errKeyboardSourceChanged
	}
	var capture contracts.NativeCaptureEvidence
	if contracts.DecodeJSON(observation.Capture, &capture) != nil {
		return observation, nil // The common capture validator rejects malformed proof.
	}
	if capture.Source.JournalInstanceID != d.JournalInstanceID || capture.Source.ControllerBinding != d.ControllerBinding {
		return observation, errKeyboardSourceChanged
	}
	observation.KeyboardVisible, err = p.keyboardCaptureEnd(ctx, d, before, beforeErr)
	return observation, err
}

// Candidates need the same window facts as complete captures. They remain
// pixel-free, retain no input frame, and never borrow another capture's state.
func (p *Provider) ObserveCandidate(ctx context.Context, d contracts.Device) (contracts.NativeCandidate, error) {
	before, beforeErr := p.keyboardCaptureStart(ctx, d)
	if err := ctx.Err(); err != nil {
		return contracts.NativeCandidate{}, err
	}
	if errors.Is(beforeErr, errKeyboardSourceChanged) {
		return contracts.NativeCandidate{}, beforeErr
	}
	candidate, err := p.PlatformProvider.ObserveCandidate(ctx, d)
	candidate.KeyboardVisible = nil
	if err != nil {
		return candidate, err
	}
	candidate.KeyboardVisible, err = p.keyboardCaptureEnd(ctx, d, before, beforeErr)
	return candidate, err
}

func windowFloatColumns(value string, count int) bool {
	const width = 8
	if len(value) != count*width {
		return false
	}
	for column := 0; column < count; column++ {
		if !windowFloatField.MatchString(strings.TrimSpace(value[column*width : (column+1)*width])) {
			return false
		}
	}
	return true
}
