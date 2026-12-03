package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
)

// Source contracts:
// https://github.com/openharmony/window_window_manager/blob/master/interfaces/innerkits/wm/wm_common.h
// https://github.com/openharmony/window_window_manager/blob/master/window_scene/session_manager/src/scene_session_manager.cpp
// DumpSessionInfo emits ZOrd=-1 for sessions which are not visible/foreground.
// WINDOW_TYPE_INPUT_METHOD_FLOAT is 2105. Names and packages are not evidence.
const inputMethodFloatWindowType = uint64(2105)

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
	invalid := func() (bool, error) { return false, errors.New("HARMONY_WINDOW_INVENTORY_INVALID") }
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

const keyboardInventoryCommand = "hidumper -s WindowManagerService -a -a"

type keyboardInventory struct {
	visible bool
}

func (p *Provider) readKeyboardInventory(ctx context.Context, d contracts.Device) (*keyboardInventory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || !hardwareUDID.MatchString(expected) {
		return nil, errors.New("HARMONY_CANONICAL_DEVICE_REQUIRED")
	}
	stage := executiontrace.Stage(ctx, "harmony.keyboard.inventory")
	out, commandErr := p.shell(ctx, d, []string{"sh", "-c", keyboardInventoryCommand})
	stage()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if commandErr != nil {
		return nil, errors.New("HARMONY_KEYBOARD_WINDOW_INVENTORY_UNAVAILABLE")
	}
	visible, err := keyboardStateFromWindowDump(out)
	if err != nil {
		return nil, err
	}
	return &keyboardInventory{visible: visible}, nil
}

func (p *Provider) keyboardVisible(ctx context.Context, d contracts.Device) (*bool, error) {
	inventory, err := p.readKeyboardInventory(ctx, d)
	if err == nil {
		visible := inventory.visible
		return &visible, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	slog.Warn("Harmony keyboard metadata unavailable", "deviceId", d.DeviceID, "error", err)
	return nil, nil
}

func (p *Provider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	if !options.Keyboard || !contracts.ObservationHasTree(projection) {
		observation, err := p.PlatformProvider.Observe(ctx, d, projection, options)
		observation.KeyboardVisible = nil
		return observation, err
	}
	ctx, cancel := context.WithTimeout(ctx, providers.NativeReadTimeout)
	defer cancel()
	observation, err := p.PlatformProvider.Observe(ctx, d, projection, options)
	if err != nil {
		return observation, err
	}
	observation.KeyboardVisible = nil
	observation.KeyboardVisible, err = p.keyboardVisible(ctx, d)
	return observation, err
}

// Ordinary semantic candidates never claim a keyboard fact.
func (p *Provider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	if !options.Keyboard {
		candidate, err := p.PlatformProvider.ObserveCandidate(ctx, d, options)
		candidate.KeyboardVisible = nil
		return candidate, err
	}
	ctx, cancel := context.WithTimeout(ctx, providers.NativeReadTimeout)
	defer cancel()
	candidate, err := p.PlatformProvider.ObserveCandidate(ctx, d, options)
	candidate.KeyboardVisible = nil
	if err != nil {
		return candidate, err
	}
	candidate.KeyboardVisible, err = p.keyboardVisible(ctx, d)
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
