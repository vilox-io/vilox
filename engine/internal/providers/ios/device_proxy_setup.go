package ios

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

const settingsApp = "com.apple.Preferences"

var (
	errProxyNetworkChanged    = errors.New("IOS_PROXY_NETWORK_CHANGED")
	errProxyNetworkUnverified = errors.New("IOS_WIFI_NETWORK_IDENTITY_UNVERIFIED")
)

type proxyUIState struct {
	SSID        string
	Configured  bool
	Host        string
	Port        string
	Off         bool
	Auto        bool
	Manual      bool
	ModeVisible bool
}

type proxyEditor struct {
	fill        func(context.Context, proxyUIState) error
	saveCommand func() (contracts.NativeCommand, error)
	submit      func(context.Context, contracts.NativeCommand) (contracts.NativeExecutionReply, error)
	observe     func(context.Context) (providers.RawObservation, error)
	open        func(context.Context, string, func(proxyUIState) error) error
}

// SetDeviceProxyWithSequence configures the current Wi-Fi network through the
// Settings UI. iOS has no shell proxy write path; the owning layer is the same
// prepared-runner device-control lane used by Harmony's WLAN settings flow.
// initialSequence is consumed from the authority-owned mutation lane before
// the first activation, then every mutation allocates a fresh sequence.
func (p *Provider) setDeviceProxyWithSequence(ctx context.Context, device contracts.Device, address string, nextSequence func(string) (string, error)) error {
	if device.Kind == "simulator" {
		return nil
	}
	if nextSequence == nil {
		return errors.New("IOS_PROXY_SEQUENCE_UNAVAILABLE")
	}
	host, port, err := splitIOSProxyAddress(address)
	if err != nil {
		return err
	}
	return p.configureWiFiProxy(ctx, device, nextSequence, proxyUIState{Configured: true, Manual: true, Host: host, Port: port}, false)
}

// firstSequenceThenAllocate consumes the sequence already allocated by the
// authority for this mutation flow before asking it for fresh sequences. The
// runner only requires monotonic dispatch order within one session, but every
// Engine-side allocation is durable state; silently discarding the first one
// would create gaps and make diagnosis look like a lost native input.
func firstSequenceThenAllocate(initial string, allocate func(string) (string, error)) func(string) (string, error) {
	var mu sync.Mutex
	pending := initial
	return func(deviceID string) (string, error) {
		mu.Lock()
		if pending != "" {
			sequence := pending
			pending = ""
			mu.Unlock()
			return sequence, nil
		}
		mu.Unlock()
		return allocate(deviceID)
	}
}

func (p *Provider) clearDeviceProxyWithSequence(ctx context.Context, device contracts.Device, address string, nextSequence func(string) (string, error)) error {
	if device.Kind == "simulator" {
		return nil
	}
	if nextSequence == nil {
		return errors.New("IOS_PROXY_SEQUENCE_UNAVAILABLE")
	}
	host, port, err := splitIOSProxyAddress(address)
	if err != nil {
		return err
	}
	return p.configureWiFiProxy(ctx, device, nextSequence, proxyUIState{Configured: true, Manual: true, Host: host, Port: port}, true)
}

func splitIOSProxyAddress(address string) (string, string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return "", "", errors.New("IOS_PROXY_ADDRESS_INVALID")
	}
	number, convErr := strconv.Atoi(port)
	if convErr != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return "", "", errors.New("IOS_PROXY_ADDRESS_INVALID")
	}
	return host, port, nil
}

func (p *Provider) configureWiFiProxy(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), desired proxyUIState, clear bool) (result error) {
	identity, err := p.proxyIdentity(device)
	if err != nil {
		return err
	}
	pending, err := p.readProxyStates(identity)
	if err != nil {
		return err
	}
	if clear && len(pending) == 0 {
		return nil
	}
	if device.SessionID == "" {
		return errors.New("IOS_PROXY_DEVICE_NOT_PREPARED")
	}
	// The execute registry derives each native command's remaining budget from
	// the context. API/manual capture callers often have no deadline at all,
	// so the device-control flow owns one bounded budget for the whole Settings
	// visit instead of depending on an incidental caller deadline.
	flowCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ctx = flowCtx
	// Capture setup must restore the surface the user was actually looking at,
	// not the runner's pinned case owner. AppContext is pinned-owner scoped and
	// would silently promote an unrelated test App after Settings; manual device
	// control therefore uses the follow-foreground scope. The runner exposes only
	// preparation-declared system surfaces plus its pinned owner in that probe,
	// so an arbitrary third-party foreground App still reads "unknown" and is
	// deliberately not retargeted.
	restoreApp := ""
	if current, err := p.FollowForegroundAppContext(ctx, device); err == nil && current != "" && current != "unknown" && current != settingsApp && current != "com.apple.springboard" {
		restoreApp = current
	}
	defer func() {
		if restoreApp == "" {
			return
		}
		if !strings.Contains(restoreApp, ".") {
			return
		}
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		defer cancel()
		if err := p.activateApp(restoreCtx, device, nextSequence, restoreApp); err != nil {
			result = errors.Join(result, fmt.Errorf("IOS_PROXY_RESTORE_APP_FAILED: %w", err))
		}
	}()
	if err := p.activateSettings(ctx, device, nextSequence); err != nil {
		return err
	}
	editor := proxyEditor{
		fill: func(ctx context.Context, target proxyUIState) error {
			return p.fillProxyEditor(ctx, device, nextSequence, target)
		},
		saveCommand: func() (contracts.NativeCommand, error) {
			selector := saveProxySelector()
			verify := map[string]any{"kind": "gone", "selector": selector}
			return settingsCommand(device, nextSequence, "save-proxy", selectorTarget(selector), map[string]any{"kind": "tap"}, verify, 8*time.Second)
		},
		submit: func(ctx context.Context, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
			return p.executeSettingsCommand(ctx, device, command, "save-proxy")
		},
		observe: func(ctx context.Context) (providers.RawObservation, error) {
			return p.observeSettings(ctx, device)
		},
		open: func(ctx context.Context, ssid string, edit func(proxyUIState) error) error {
			return p.withWiFiProxyEditor(ctx, device, nextSequence, ssid, edit)
		},
	}
	// A phone can have unfinished captures on several WLANs. Only the
	// observed SSID identifies the original settings to restore.
	return editor.open(ctx, "", func(current proxyUIState) error {
		if clear {
			state, found := pending[current.SSID]
			if !found {
				return errProxyNetworkChanged
			}
			desired.Host, desired.Port = state.WrittenHost, state.WrittenPort
			return p.clearOwnedProxyUIState(ctx, identity, current, desired, editor)
		}
		return p.setOwnedProxyUIState(ctx, identity, current, desired, editor)
	})
}

func (p *Provider) withWiFiProxyEditor(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), expectedSSID string, edit func(proxyUIState) error) error {
	page, err := p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	for depth := 0; depth < 4 && !settingsWiFiListVisible(page) && !settingsRootVisible(page); depth++ {
		if !backButtonVisible(page) {
			break
		}
		if err := p.tapSettings(ctx, device, nextSequence, "settings-back", backButtonSelector(), 6*time.Second); err != nil {
			return err
		}
		page, err = p.observeSettings(ctx, device)
		if err != nil {
			return err
		}
	}
	if !settingsWiFiListVisible(page) {
		if !settingsRootVisible(page) {
			return errors.New("IOS_SETTINGS_ROOT_UNAVAILABLE")
		}
		// Settings preserves the root list's scroll position. The Wi-Fi row is
		// near the top and disappears from the tree when it goes offscreen.
		for reveal := 0; !settingsWiFiRowInViewport(page); reveal++ {
			if reveal == 6 {
				return errors.New("IOS_WIFI_ROW_UNAVAILABLE")
			}
			if err := p.dragSettingsRootTowardTop(ctx, device, nextSequence, page); err != nil {
				return err
			}
			page, err = p.observeSettings(ctx, device)
			if err != nil {
				return err
			}
			if !settingsRootVisible(page) {
				return errors.New("IOS_SETTINGS_ROOT_UNAVAILABLE")
			}
		}
		// Both pages can expose selected cells during the push transition.
		// Wait for the root's Wi-Fi row to leave before reading the network.
		row := wifiRowSelector()
		verify := map[string]any{"kind": "gone", "selector": row}
		if err := p.actSettings(ctx, device, nextSequence, "open-wifi", row, map[string]any{"kind": "tap"}, verify, 10*time.Second); err != nil {
			return err
		}
		page, err = p.observeSettings(ctx, device)
		if err != nil {
			return err
		}
	}
	if !settingsWiFiListVisible(page) {
		return errors.New("IOS_WIFI_PAGE_UNAVAILABLE")
	}
	ssid := connectedNetworkSSID(page)
	if ssid == "" {
		return errProxyNetworkUnverified
	}
	if expectedSSID != "" && ssid != expectedSSID {
		return errProxyNetworkChanged
	}
	page, err = p.openNetworkDetail(ctx, device, nextSequence, page, ssid)
	if err != nil {
		return err
	}
	// The network detail table virtualizes its lower rows and iOS may expose
	// their static text before the owning cell is actually visible. Target the
	// cell's own bounds instead of scrollUntil: in iOS 26 the row's hit area
	// stays invisible to XCTest even when fully rendered, so scrollUntil never
	// observes its completion condition. Swiping a fixed amount and then
	// re-observing the cell's frame is the only deterministic signal left.
	configurePoint, err := p.revealConfigureProxy(ctx, device, nextSequence, page)
	if err != nil {
		return err
	}
	// iOS navigation into the proxy editor animates after the tap completes.
	// The act lane reports input delivery, not page transition, so without a
	// completion guard the very next observe can still see the detail page.
	// Wait for the editor's 保存 button — that button exists only inside the
	// editor and only there replaces the detail page's 编辑.
	openVerify := map[string]any{"kind": "appears", "selector": map[string]any{"kind": "or", "locators": []any{
		map[string]any{"role": "button", "text": "保存"},
		map[string]any{"role": "button", "text": "存储"},
		map[string]any{"role": "button", "text": "Save"},
	}}}
	if err := p.actSettingsAtPoint(ctx, device, nextSequence, "open-configure-proxy", configurePoint, map[string]any{"kind": "tap"}, openVerify, 10*time.Second); err != nil {
		return err
	}
	page, err = p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	if err := verifyProxyNetwork(page, ssid, true); err != nil {
		return err
	}
	current, ok := readProxyUIState(page)
	if !ok {
		return errors.New("IOS_PROXY_PAGE_UNAVAILABLE")
	}
	if current.Auto {
		return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
	}
	if current.Off == current.Manual {
		return errors.New("IOS_PROXY_MODE_STATE_UNAVAILABLE")
	}
	current.SSID = ssid
	return edit(current)
}

func proxyEndpointMatches(state proxyUIState, host, port string) bool {
	return state.Host == host && state.Port == port
}

func checkProxySnapshot(state deviceProxyState, current proxyUIState) error {
	if current.SSID == "" {
		return errProxyNetworkUnverified
	}
	if state.SSID != current.SSID {
		return errProxyNetworkChanged
	}
	if !current.ModeVisible || current.Auto || current.Off == current.Manual {
		return errors.New("IOS_PROXY_MODE_STATE_UNAVAILABLE")
	}
	if current.Manual && (current.Host == "" || current.Port == "") {
		return errors.New("IOS_PROXY_VALUE_UNVERIFIED")
	}
	return nil
}

func proxyStateMatchesCurrent(state deviceProxyState, current proxyUIState) bool {
	return current.Manual && state.matchesAddress(current.Host, current.Port)
}

func (p *Provider) setOwnedProxyUIState(ctx context.Context, identity string, current, desired proxyUIState, editor proxyEditor) error {
	state, hadState, err := p.readProxyState(identity, current.SSID)
	if err != nil {
		return err
	}
	if hadState {
		if err := checkProxySnapshot(state, current); err != nil {
			return err
		}
		if proxyStateMatchesCurrent(state, current) {
			if proxyEndpointMatches(current, desired.Host, desired.Port) {
				return nil
			}
			return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
		}
		// The record for this network no longer matches the device: either the
		// user replaced the values or the proxy was already turned off. The
		// ownership claim is stale for this network only; other networks keep
		// their pending restore.
		if err := p.deleteProxyState(identity, current.SSID); err != nil {
			return err
		}
	}
	if current.Manual && proxyEndpointMatches(current, desired.Host, desired.Port) {
		return nil
	}
	if !manualProxyWriteAllowed(current, desired) {
		return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
	}
	original := deviceProxyState{
		SSID:         current.SSID,
		OriginalMode: "manual",
		OriginalHost: current.Host,
		OriginalPort: current.Port,
		WrittenHost:  desired.Host,
		WrittenPort:  desired.Port,
	}
	if current.Off {
		original.OriginalMode = "off"
	}
	desired.SSID = current.SSID
	save, err := editor.prepare(ctx, desired)
	if err != nil {
		return err
	}
	if err := p.saveProxyState(identity, original); err != nil {
		return err
	}
	effect, saveErr := editor.save(ctx, save, desired)
	if effect == "not_applied" {
		return errors.Join(saveErr, p.deleteProxyState(identity, original.SSID))
	}
	if saveErr == nil || effect != "applied" || errors.Is(saveErr, errProxyNetworkChanged) || errors.Is(saveErr, errProxyNetworkUnverified) {
		return saveErr
	}
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err = editor.open(rollbackCtx, original.SSID, func(saved proxyUIState) error {
		if err := checkProxySnapshot(original, saved); err != nil {
			return err
		}
		if saved.Off && original.OriginalMode == "off" {
			return p.deleteProxyState(identity, original.SSID)
		}
		if !proxyStateMatchesCurrent(original, saved) {
			return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
		}
		return p.restoreProxy(rollbackCtx, identity, original, editor)
	})
	if err != nil {
		return errors.Join(saveErr, fmt.Errorf("IOS_PROXY_ROLLBACK_FAILED: %w", err))
	}
	return saveErr
}

func (p *Provider) clearOwnedProxyUIState(ctx context.Context, identity string, current, desired proxyUIState, editor proxyEditor) error {
	state, hadState, err := p.readProxyState(identity, current.SSID)
	if err != nil {
		return err
	}
	if !hadState || !state.matchesAddress(desired.Host, desired.Port) {
		return nil
	}
	if err := checkProxySnapshot(state, current); err != nil {
		return err
	}
	if !proxyStateMatchesCurrent(state, current) {
		// Either capture was already turned off or the user changed the fields
		// during capture. Both are newer device facts; consume only the stale
		// ownership record.
		return p.deleteProxyState(identity, current.SSID)
	}
	return p.restoreProxy(ctx, identity, state, editor)
}

func (p *Provider) restoreProxy(ctx context.Context, identity string, state deviceProxyState, editor proxyEditor) error {
	restore, err := state.originalProxy()
	if err != nil {
		return err
	}
	save, err := editor.prepare(ctx, restore)
	if err != nil {
		return err
	}
	if _, err := editor.save(ctx, save, restore); err != nil {
		return err
	}
	return p.deleteProxyState(identity, state.SSID)
}

// manualProxyWriteAllowed protects a pre-existing manual endpoint. Any nonempty
// host or port belongs to the user until the complete pair exactly matches the
// capture address Vilox is being asked to write. Checking only the host would
// overwrite a same-host/different-port configuration; checking only complete
// pairs would overwrite a partially filled form.
func manualProxyWriteAllowed(current, desired proxyUIState) bool {
	return current.Host == "" && current.Port == "" || current.Host == desired.Host && current.Port == desired.Port
}

func (p *Provider) activateSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error)) error {
	sequence, err := nextSequence(device.DeviceID)
	if err != nil {
		return err
	}
	reply, err := p.Registry.ExecuteDiagnostic(ctx, device, contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "ios-proxy-activate-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "activate",
		Params:          map[string]any{"app": settingsApp},
		TimeoutMs:       int64((10 * time.Second).Milliseconds()),
	})
	if err != nil {
		return err
	}
	return completedReply(reply, "IOS_SETTINGS_ACTIVATE_FAILED")
}

func (p *Provider) activateApp(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), app string) error {
	sequence, err := nextSequence(device.DeviceID)
	if err != nil {
		return err
	}
	reply, err := p.Registry.ExecuteDiagnostic(ctx, device, contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "ios-proxy-restore-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "activate",
		Params:          map[string]any{"app": app},
		TimeoutMs:       int64((10 * time.Second).Milliseconds()),
	})
	if err != nil {
		return err
	}
	return completedReply(reply, "IOS_APP_RESTORE_FAILED")
}

func (p *Provider) observeSettings(ctx context.Context, device contracts.Device) (providers.RawObservation, error) {
	page, err := p.Observe(ctx, device, contracts.ObserveTree, providers.CaptureOptions{FollowForeground: true})
	if err != nil {
		return page, err
	}
	if err := providers.ValidateObservation(page, device); err != nil {
		return page, err
	}
	if page.AppContext != settingsApp {
		return page, errors.New("IOS_SETTINGS_NOT_FOREGROUND")
	}
	if page.TreeComplete != nil && !*page.TreeComplete {
		return page, errors.New("IOS_SETTINGS_TREE_INCOMPLETE")
	}
	return page, nil
}

func (p *Provider) tapSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, timeout time.Duration) error {
	return p.actSettings(ctx, device, nextSequence, stage, selector, map[string]any{"kind": "tap"}, nil, timeout)
}

func (p *Provider) tapSettingsAtPoint(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, point []float64, timeout time.Duration) error {
	return p.actSettingsAtPoint(ctx, device, nextSequence, stage, point, map[string]any{"kind": "tap"}, nil, timeout)
}

func (p *Provider) typeSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, text string, timeout time.Duration) error {
	return p.actSettings(ctx, device, nextSequence, stage, selector, map[string]any{"kind": "type", "text": text, "mode": "replace"}, map[string]any{"kind": "valueEquals", "value": text}, timeout)
}

func (p *Provider) swipeSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage, direction string, timeout time.Duration) error {
	action := map[string]any{"kind": "swipe", "direction": direction}
	// directional swipe requires a scroll surface as its target; the Settings
	// table is the only scrollable container on these pages.
	scrollable := map[string]any{"role": "table", "scrollable": true}
	return p.actSettings(ctx, device, nextSequence, stage, scrollable, action, nil, timeout)
}

func (p *Provider) dragSettingsRootTowardTop(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), page providers.RawObservation) error {
	if len(page.Tree) == 0 || len(page.Tree[0].Bounds) != 4 {
		return errors.New("IOS_SETTINGS_VIEWPORT_UNAVAILABLE")
	}
	bounds := page.Tree[0].Bounds
	if bounds[2] <= bounds[0] || bounds[3] <= bounds[1] {
		return errors.New("IOS_SETTINGS_VIEWPORT_UNAVAILABLE")
	}
	// The Settings root can scroll even when XCTest exposes no usable table
	// target for a directional swipe. Drag inside the observed viewport.
	x := float64(bounds[0]+bounds[2]) / 2
	top, height := float64(bounds[1]), float64(bounds[3]-bounds[1])
	from := []float64{x, top + height*0.35}
	to := []float64{x, top + height*0.70}
	action := map[string]any{
		"kind":       "drag",
		"durationMs": 800,
		"to":         map[string]any{"point": to},
	}
	return p.actSettingsAtPoint(ctx, device, nextSequence, "reveal-wifi-row", from, action, nil, 4*time.Second)
}

func (p *Provider) actSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, action map[string]any, verify map[string]any, timeout time.Duration) error {
	return p.actSettingsWithTarget(ctx, device, nextSequence, stage, selectorTarget(selector), action, verify, timeout)
}

func (p *Provider) actSettingsAtPoint(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, point []float64, action map[string]any, verify map[string]any, timeout time.Duration) error {
	if len(point) != 2 {
		return errors.New("IOS_PROXY_TARGET_POINT_INVALID")
	}
	return p.actSettingsWithTarget(ctx, device, nextSequence, stage, map[string]any{"point": point}, action, verify, timeout)
}

func selectorTarget(selector any) map[string]any {
	if selector == nil {
		return nil
	}
	return map[string]any{"selector": selector}
}

func (p *Provider) actSettingsWithTarget(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, target map[string]any, action map[string]any, verify map[string]any, timeout time.Duration) error {
	command, err := settingsCommand(device, nextSequence, stage, target, action, verify, timeout)
	if err != nil {
		return err
	}
	_, err = p.executeSettingsCommand(ctx, device, command, stage)
	return err
}

func settingsCommand(device contracts.Device, nextSequence func(string) (string, error), stage string, target map[string]any, action map[string]any, verify map[string]any, timeout time.Duration) (contracts.NativeCommand, error) {
	sequence, err := nextSequence(device.DeviceID)
	if err != nil {
		return contracts.NativeCommand{}, err
	}
	params := map[string]any{
		"app":              settingsApp,
		"action":           action,
		"timeoutMs":        timeout.Milliseconds(),
		"capture":          "none",
		"followForeground": true,
	}
	if target != nil {
		params["target"] = target
	}
	if verify != nil {
		params["verify"] = verify
	}
	return contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "ios-proxy-" + stage + "-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          params,
		TimeoutMs:       timeout.Milliseconds(),
	}, nil
}

func (p *Provider) executeSettingsCommand(ctx context.Context, device contracts.Device, command contracts.NativeCommand, stage string) (contracts.NativeExecutionReply, error) {
	reply, err := p.Registry.ExecuteDiagnostic(ctx, device, command)
	if err != nil {
		return reply, err
	}
	if err := completedReply(reply, "IOS_PROXY_STEP_FAILED"); err != nil {
		return reply, fmt.Errorf("%w: %s", err, stage)
	}
	return reply, nil
}

func completedReply(reply contracts.NativeExecutionReply, fallback string) error {
	if reply.Status == "completed" {
		return nil
	}
	if reply.Code != "" {
		return errors.New(reply.Code)
	}
	return errors.New(fallback)
}

func textFilterSelector(role, zh, en string) any {
	return map[string]any{"kind": "or", "locators": []any{
		map[string]any{"kind": "filter", "locator": map[string]any{"role": role, "enabled": true}, "hasText": zh},
		map[string]any{"kind": "filter", "locator": map[string]any{"role": role, "enabled": true}, "hasText": en},
	}}
}

func textOrIDSelector(id, role, zh, en string) any {
	locators := []any{}
	if id != "" {
		locators = append(locators, map[string]any{"id": id, "enabled": true})
	}
	locators = append(locators,
		map[string]any{"role": role, "text": zh, "enabled": true},
		map[string]any{"role": role, "text": en, "enabled": true},
	)
	return map[string]any{"kind": "or", "locators": locators}
}

func exactTextSelector(role, zh, en string) any {
	return map[string]any{"kind": "or", "locators": []any{
		map[string]any{"role": role, "text": zh, "enabled": true},
		map[string]any{"role": role, "text": en, "enabled": true},
	}}
}

func actionableTextSelector(zh, en string) any {
	return map[string]any{"kind": "or", "locators": []any{
		exactTextSelector("cell", zh, en),
		exactTextSelector("button", zh, en),
		exactTextSelector("staticText", zh, en),
		exactTextSelector("generic", zh, en),
	}}
}

func wifiRowSelector() any {
	// The Settings root exposes Wi-Fi as a stable button id. Do not fall back to
	// a broad cell/hasText query here: inside the Wi-Fi list every network row
	// contains a Wi-Fi icon or caption, so that fallback becomes ambiguous or
	// selects the wrong row when the id is absent.
	return map[string]any{"id": "com.apple.settings.wifi", "enabled": true}
}

func cellTextFilterSelector(zh, en string) any {
	return map[string]any{"kind": "or", "locators": []any{
		map[string]any{"kind": "filter", "locator": map[string]any{"role": "cell", "enabled": true}, "hasText": zh},
		map[string]any{"kind": "filter", "locator": map[string]any{"role": "cell", "enabled": true}, "hasText": en},
	}}
}

func actionableRowSelector(zh, en string) any {
	return map[string]any{"kind": "or", "locators": []any{
		cellTextFilterSelector(zh, en),
		textFilterSelector("button", zh, en),
	}}
}

func configureProxySelector() any {
	// The row is the tap target. Its static text can remain readable while the
	// cell is virtualized below the viewport, so intentionally do not match the
	// static text here.
	return cellTextFilterSelector("配置代理", "Configure Proxy")
}

func manualProxySelector() any {
	return actionableRowSelector("手动", "Manual")
}

func offProxySelector() any {
	return actionableRowSelector("关闭", "Off")
}

func saveProxySelector() any {
	// iOS 26 renders the proxy editor save button as "保存"; older releases
	// labelled it "存储". Both must be admitted because either can appear
	// depending on the device OS.
	//
	// enabled is intentionally absent: the runner's admission always requires
	// the target to be enabled regardless of what the selector asks for
	// (TARGET_NOT_ENABLED), so the gate here does no admission work. But the
	// same selector is reused as the gone-verify target — Swift implements
	// "gone" against request.target.selector, not verify.selector — and as
	// soon as the user taps Save the button flips to enabled=false while the
	// editor is still animating away. An enabled=true gate would therefore
	// satisfy "gone" the instant the tap lands, before the editor has popped,
	// and the post-save readback would race the detail page's materialization.
	// Matching only role+text keeps the same node eligible across the
	// enabled/disabled transition, so "gone" only fires when the button is
	// truly offscreen.
	return map[string]any{"kind": "or", "locators": []any{
		map[string]any{"role": "button", "text": "保存"},
		map[string]any{"role": "button", "text": "存储"},
		map[string]any{"role": "button", "text": "Save"},
	}}
}

func serverFieldSelector() any {
	return editableFieldSelector("服务器", "Server")
}

func portFieldSelector() any {
	return editableFieldSelector("端口", "Port")
}

func editableFieldSelector(zh, en string) any {
	// Settings table inputs commonly expose neither a label nor a placeholder on
	// the text field itself; the static label is a sibling inside the same cell.
	// Prefer that structural row, with direct label/placeholder as a fallback for
	// versions that annotate the field.
	row := cellTextFilterSelector(zh, en)
	return map[string]any{"kind": "or", "locators": []any{
		map[string]any{"kind": "descendant", "ancestor": row, "locator": map[string]any{"editable": true, "enabled": true}},
		map[string]any{"kind": "and", "locators": []any{map[string]any{"editable": true}, map[string]any{"placeholder": zh}}},
		map[string]any{"kind": "and", "locators": []any{map[string]any{"editable": true}, map[string]any{"placeholder": en}}},
		map[string]any{"kind": "and", "locators": []any{map[string]any{"editable": true}, map[string]any{"label": zh}}},
		map[string]any{"kind": "and", "locators": []any{map[string]any{"editable": true}, map[string]any{"label": en}}},
	}}
}

func (p *Provider) fillProxyEditor(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), desired proxyUIState) error {
	if desired.Off {
		return p.tapSettings(ctx, device, nextSequence, "select-proxy-off", offProxySelector(), 8*time.Second)
	}
	if err := p.tapSettings(ctx, device, nextSequence, "select-proxy-manual", manualProxySelector(), 8*time.Second); err != nil {
		return err
	}
	if err := p.typeSettings(ctx, device, nextSequence, "type-proxy-host", serverFieldSelector(), desired.Host, 8*time.Second); err != nil {
		return err
	}
	return p.typeSettings(ctx, device, nextSequence, "type-proxy-port", portFieldSelector(), desired.Port, 8*time.Second)
}

func (editor proxyEditor) prepare(ctx context.Context, desired proxyUIState) (contracts.NativeCommand, error) {
	if desired.SSID == "" {
		return contracts.NativeCommand{}, errProxyNetworkUnverified
	}
	if err := editor.fill(ctx, desired); err != nil {
		return contracts.NativeCommand{}, err
	}
	page, err := editor.observe(ctx)
	if err != nil {
		return contracts.NativeCommand{}, err
	}
	if err := verifyProxyNetwork(page, desired.SSID, true); err != nil {
		return contracts.NativeCommand{}, err
	}
	draft, ok := readProxyUIState(page)
	if !ok || draft.Auto || draft.Manual != desired.Manual || draft.Off != desired.Off || desired.Manual && !proxyEndpointMatches(draft, desired.Host, desired.Port) {
		return contracts.NativeCommand{}, errors.New("IOS_PROXY_DRAFT_MISMATCH")
	}
	return editor.saveCommand()
}

func proxySaveEffect(reply contracts.NativeExecutionReply, err error) string {
	if reply.Act != nil {
		return reply.Act.Effect
	}
	var transport *providers.TransportError
	if err == providers.ErrNativeBindingUnavailable || errors.As(err, &transport) && !transport.Written {
		return "not_applied"
	}
	return "unknown"
}

func (editor proxyEditor) save(ctx context.Context, command contracts.NativeCommand, desired proxyUIState) (string, error) {
	reply, err := editor.submit(ctx, command)
	effect := proxySaveEffect(reply, err)
	switch effect {
	case "not_applied":
		if err == nil {
			err = errors.New("IOS_PROXY_NOT_APPLIED")
		}
	case "applied":
		if err == nil {
			err = editor.verifySaved(ctx, desired)
		}
	default:
		if err != nil {
			return "unknown", fmt.Errorf("IOS_PROXY_SAVE_UNCONFIRMED: %w", err)
		}
		return "unknown", errors.New("IOS_PROXY_SAVE_UNCONFIRMED")
	}
	return effect, err
}

func (editor proxyEditor) verifySaved(ctx context.Context, desired proxyUIState) error {
	page, err := editor.observe(ctx)
	if err != nil {
		return err
	}
	if err := verifyProxyNetwork(page, desired.SSID, false); err != nil {
		return err
	}
	// iOS pops back to the network detail page after Save. The detail row's
	// mode caption is the only durable evidence — reading the editor's draft
	// values here would mistake input delivery for a committed write. The
	// caption read itself is the detail-page proof: it can only succeed when
	// the 配置代理 row is present in the tree, which only happens on the
	// detail page. networkDetailVisible is intentionally not used here —
	// its visible-gated markers (IP 地址 etc.) may still be invisible during
	// the pop transition even though the proxy row's virtualized text is
	// already in the tree, and rejecting that frame would misdiagnose a
	// successful write as unverified.
	summary, ok := readProxyDetailSummary(page)
	if !ok {
		return errors.New("IOS_PROXY_WRITE_UNVERIFIED")
	}
	if summary.Off != desired.Off || summary.Manual != desired.Manual {
		return errors.New("IOS_PROXY_NOT_APPLIED")
	}
	return nil
}

func flattenTree(nodes []contracts.UINode) []contracts.UINode {
	out := []contracts.UINode{}
	var visit func([]contracts.UINode)
	visit = func(items []contracts.UINode) {
		for _, node := range items {
			out = append(out, node)
			visit(node.Children)
		}
	}
	visit(nodes)
	return out
}

func nodeText(node contracts.UINode) string {
	parts := []string{node.Text, node.ID}
	if node.Label != nil {
		parts = append(parts, *node.Label)
	}
	if node.Placeholder != nil {
		parts = append(parts, *node.Placeholder)
	}
	return strings.Join(parts, "\x00")
}

func nodeVisible(node contracts.UINode) bool {
	return node.Visible == nil || *node.Visible
}

func nodeSubtreeMatchesText(node contracts.UINode, values ...string) bool {
	for _, child := range flattenTree(append([]contracts.UINode{node}, node.Children...)) {
		if nodeMatchesText(child, values...) {
			return true
		}
	}
	return false
}

func nodeMatchesText(node contracts.UINode, values ...string) bool {
	if !nodeVisible(node) {
		return false
	}
	text := nodeText(node)
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

func anyNode(page providers.RawObservation, match func(contracts.UINode) bool) bool {
	for _, node := range flattenTree(page.Tree) {
		if match(node) {
			return true
		}
	}
	return false
}

func settingsRootVisible(page providers.RawObservation) bool {
	if backButtonVisible(page) {
		return false
	}
	return anyNode(page, func(node contracts.UINode) bool {
		if !nodeVisible(node) || node.Role == nil || (*node.Role != "button" && *node.Role != "cell") {
			return false
		}
		// The root entries share an ID prefix even when Wi-Fi is offscreen.
		return strings.HasPrefix(node.ID, "com.apple.settings.")
	})
}

func settingsWiFiRowInViewport(page providers.RawObservation) bool {
	if len(page.Tree) == 0 || len(page.Tree[0].Bounds) != 4 {
		return false
	}
	viewport := page.Tree[0].Bounds
	// XCTest can mark a clipped row visible. Keep it away from the top
	// edge, where the status bar can receive the tap instead.
	contentTop := viewport[1] + (viewport[3]-viewport[1])/10
	return anyNode(page, func(node contracts.UINode) bool {
		if !nodeVisible(node) || node.Role == nil || (*node.Role != "button" && *node.Role != "cell") ||
			node.ID != "com.apple.settings.wifi" || len(node.Bounds) != 4 {
			return false
		}
		left, top, right, bottom := node.Bounds[0], node.Bounds[1], node.Bounds[2], node.Bounds[3]
		return right > left && bottom > top &&
			left >= viewport[0] && right <= viewport[2] && top >= contentTop && bottom < viewport[3]
	})
}

func settingsWiFiListVisible(page providers.RawObservation) bool {
	return anyNode(page, func(node contracts.UINode) bool {
		return nodeVisible(node) && node.Role != nil && *node.Role == "switch" && nodeMatchesText(node, "无线局域网", "Wi-Fi")
	})
}

// backButtonVisible reports whether the navigation bar's back chevron is on
// screen. Settings exposes it with the stable id BackButton regardless of
// which page is foreground, and the destination title lives on the button
// text but plays no role in admission — the loop that uses this re-observes
// after every tap and stops as soon as the Wi-Fi list or the root appears.
func backButtonVisible(page providers.RawObservation) bool {
	return anyNode(page, func(node contracts.UINode) bool {
		return nodeVisible(node) && node.Role != nil && *node.Role == "button" && node.ID == "BackButton"
	})
}

func backButtonSelector() any {
	return map[string]any{"id": "BackButton", "enabled": true}
}

func connectedNetworkCell(page providers.RawObservation) *contracts.UINode {
	var selected *contracts.UINode
	for _, node := range flattenTree(page.Tree) {
		if !nodeVisible(node) || node.Role == nil || *node.Role != "cell" || node.Selected == nil || !*node.Selected {
			continue
		}
		if selected != nil {
			return nil
		}
		selected = &node
	}
	return selected
}

func connectedNetworkSSID(page providers.RawObservation) string {
	cell := connectedNetworkCell(page)
	if cell == nil {
		return ""
	}
	var ssid string
	for _, child := range cell.Children {
		if !nodeVisible(child) || child.TypeName != "staticText" || child.Text == "" {
			continue
		}
		if cell.Text != child.Text && !strings.HasPrefix(cell.Text, child.Text+", ") {
			continue
		}
		if ssid != "" {
			return ""
		}
		ssid = child.Text
	}
	return ssid
}

// openNetworkDetail sends the point-only detail tap after two independent
// Wi-Fi-list observations agree on the same network and accessory point. The
// first activation frame can still be sliding in; because a landed tap cannot
// be replayed safely, geometry must settle before the single dispatch.
func (p *Provider) openNetworkDetail(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), page providers.RawObservation, ssid string) (providers.RawObservation, error) {
	const budget = 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	last := connectedNetworkDetailEntry(page)
	if last == nil {
		return page, errors.New("IOS_WIFI_DETAIL_ENTRY_UNAVAILABLE")
	}
	for {
		next, err := p.observeSettings(ctx, device)
		if err != nil {
			return next, err
		}
		if !settingsWiFiListVisible(next) {
			return next, errors.New("IOS_WIFI_PAGE_UNAVAILABLE")
		}
		currentSSID := connectedNetworkSSID(next)
		if currentSSID == "" {
			return next, errProxyNetworkUnverified
		}
		if currentSSID != ssid {
			return next, errProxyNetworkChanged
		}
		detail := connectedNetworkDetailEntry(next)
		if detail == nil {
			return next, errors.New("IOS_WIFI_DETAIL_ENTRY_UNAVAILABLE")
		}
		if slices.Equal(last, detail) {
			if err := p.tapSettingsAtPoint(ctx, device, nextSequence, "open-network-detail", detail, budget); err != nil {
				return next, err
			}
			break
		}
		last = detail
	}
	// The push animation can expose the outgoing list and the incoming
	// detail together. Only read after the tap, under the same deadline.
	pending := errors.New("IOS_WIFI_NETWORK_DETAIL_UNAVAILABLE")
	for ctx.Err() == nil {
		next, err := p.observeSettings(ctx, device)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return next, pending
			}
			return next, err
		}
		if !networkDetailVisible(next) {
			continue
		}
		pending = verifyProxyNetwork(next, ssid, false)
		if !errors.Is(pending, errProxyNetworkUnverified) {
			return next, pending
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return page, ctx.Err()
	}
	return page, pending
}

func verifyProxyNetwork(page providers.RawObservation, ssid string, editor bool) error {
	var observed string
	for _, bar := range flattenTree(page.Tree) {
		if !nodeVisible(bar) || bar.TypeName != "navigationBar" {
			continue
		}
		if editor && bar.ID != "配置代理" && bar.ID != "Configure Proxy" {
			return errProxyNetworkUnverified
		}
		for _, child := range bar.Children {
			if !nodeVisible(child) {
				continue
			}
			if editor {
				if child.ID != "BackButton" || child.Role == nil || *child.Role != "button" {
					continue
				}
			} else if child.TypeName != "staticText" || child.Text != bar.ID {
				continue
			}
			if observed != "" || child.Text == "" {
				return errProxyNetworkUnverified
			}
			observed = child.Text
		}
	}
	if observed == "" || ssid == "" {
		return errProxyNetworkUnverified
	}
	// iOS can omit trailing spaces in both navigation titles. The selected
	// network row and saved proxy state still use the exact SSID.
	if observed != ssid && observed != strings.TrimRight(ssid, " ") {
		return errProxyNetworkChanged
	}
	return nil
}

// connectedNetworkDetailEntry returns the centre of the connected network's
// detail accessory in capture pixels. iOS 26 exposes the ⓘ button with
// enabled=true but visible=false because XCTest marks the transparent hit
// area invisible; routing the tap through the runner's point lane bypasses
// that hit-test gate, while a selector tap would never land. The a11y bounds
// and the runner point transform share the same physical-pixel space, so no
// scaling is needed here.
func connectedNetworkDetailEntry(page providers.RawObservation) []float64 {
	cell := connectedNetworkCell(page)
	if cell == nil {
		return nil
	}
	var point []float64
	for _, child := range flattenTree(cell.Children) {
		if !childVisibleText(child, "更多信息", "More Info") {
			continue
		}
		if point != nil || len(child.Bounds) != 4 || child.Bounds[2] <= child.Bounds[0] || child.Bounds[3] <= child.Bounds[1] {
			return nil
		}
		point = []float64{float64(child.Bounds[0]+child.Bounds[2]) / 2, float64(child.Bounds[1]+child.Bounds[3]) / 2}
	}
	return point
}

// configureProxyCell locates the cell owning the 配置代理 row. It is the
// single matcher shared by the reveal loop and the post-save detail summary;
// both must agree on which cell carries the proxy mode. The cell's static
// text is empty — the label lives on a generic child — and in iOS 26 every
// descendant exposes visible=false because XCTest hit-test is blocked by the
// Home indicator, so admission cannot use any visible-gated text lookup.
func configureProxyCell(page providers.RawObservation) (contracts.UINode, bool) {
	for _, node := range flattenTree(page.Tree) {
		if node.Role == nil || *node.Role != "cell" {
			continue
		}
		if !cellSubtreeContainsTextIgnoreVisibility(node, "配置代理", "Configure Proxy") {
			continue
		}
		return node, true
	}
	return contracts.UINode{}, false
}

// Require the label inside its own row. Other cells can be taller warning
// banners and tell us nothing about whether this row has finished rendering.
func configureProxyLabelInside(cell contracts.UINode) bool {
	for _, child := range flattenTree(cell.Children) {
		text := child.Text
		if child.Label != nil && text == "" {
			text = *child.Label
		}
		if text != "配置代理" && text != "Configure Proxy" {
			continue
		}
		if len(child.Bounds) != 4 {
			continue
		}
		left, top, right, bottom := child.Bounds[0], child.Bounds[1], child.Bounds[2], child.Bounds[3]
		if right > left && bottom > top &&
			left >= cell.Bounds[0] && right <= cell.Bounds[2] &&
			top > cell.Bounds[1] && bottom < cell.Bounds[3] {
			return true
		}
	}
	return false
}

// cellSubtreeContainsTextIgnoreVisibility reports whether any descendant of
// node carries one of the given texts, ignoring the visibility fact. The
// network detail table virtualizes its lower rows: their static text stays
// in the tree with visible=false even when fully rendered, because XCTest
// hit-test is blocked by the Home indicator. The frame centre and dimensions
// are the visibility evidence here — the text is only an identity hint.
func cellSubtreeContainsTextIgnoreVisibility(node contracts.UINode, values ...string) bool {
	for _, child := range flattenTree(append([]contracts.UINode{node}, node.Children...)) {
		text := nodeText(child)
		for _, value := range values {
			if strings.Contains(text, value) {
				return true
			}
		}
	}
	return false
}

// verticalScrollThumbBounds reads the system table's vertical scroll thumb.
// The network detail table virtualizes rows below the viewport and reports
// their frames as a zero-height strip at the screen bottom, so the proxy row's
// own frame cannot prove whether a swipe moved the page. The thumb is outside
// the row tree and changes with the table's actual scroll position.
func verticalScrollThumbBounds(page providers.RawObservation) []int64 {
	for _, node := range flattenTree(page.Tree) {
		text := nodeText(node)
		if !strings.Contains(text, "垂直滚动条") && !strings.Contains(text, "Vertical scroll bar") {
			continue
		}
		for _, child := range node.Children {
			if len(child.Bounds) == 4 && child.Bounds[2] > child.Bounds[0] && child.Bounds[3] > child.Bounds[1] {
				return child.Bounds
			}
		}
	}
	return nil
}

// XCTest can mark the rendered proxy row invisible and clip it against the
// Home indicator. Use the row and label's live geometry, then wait for the
// row's position to settle before returning its center in capture pixels.
func (p *Provider) revealConfigureProxy(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), page providers.RawObservation) ([]float64, error) {
	if len(page.Tree) == 0 || len(page.Tree[0].Bounds) != 4 {
		return nil, errors.New("IOS_VIEWPORT_HEIGHT_UNAVAILABLE")
	}
	viewport := page.Tree[0].Bounds
	if viewport[3] <= viewport[1] {
		return nil, errors.New("IOS_VIEWPORT_HEIGHT_UNAVAILABLE")
	}
	current := page
	var lastThumb []int64
	var stableBounds []int64
	for attempt := 0; attempt < 6; attempt++ {
		cell, found := configureProxyCell(current)
		bounds := cell.Bounds
		if found && len(bounds) == 4 {
			left, top, right, bottom := bounds[0], bounds[1], bounds[2], bounds[3]
			admitted := right > left && bottom > top &&
				left >= viewport[0] && right <= viewport[2] &&
				top >= viewport[1] && bottom < viewport[3] &&
				configureProxyLabelInside(cell)
			if admitted {
				if slices.Equal(bounds, stableBounds) {
					return []float64{float64(left+right) / 2, float64(top+bottom) / 2}, nil
				}
				stableBounds = bounds
				lastThumb = nil
				next, err := p.observeSettings(ctx, device)
				if err != nil {
					return nil, err
				}
				current = next
				continue
			}
		}
		thumb := verticalScrollThumbBounds(current)
		if thumb != nil && slices.Equal(thumb, lastThumb) {
			return nil, errors.New("IOS_CONFIGURE_PROXY_SCROLL_NO_PROGRESS")
		}
		lastThumb = thumb
		stableBounds = nil
		if err := p.swipeSettings(ctx, device, nextSequence, "reveal-configure-proxy", "up", 4*time.Second); err != nil {
			return nil, err
		}
		next, err := p.observeSettings(ctx, device)
		if err != nil {
			return nil, err
		}
		current = next
	}
	return nil, errors.New("IOS_CONFIGURE_PROXY_UNAVAILABLE")
}

func networkDetailVisible(page providers.RawObservation) bool {
	if settingsWiFiListVisible(page) {
		return false
	}
	return anyNode(page, func(node contracts.UINode) bool {
		return nodeVisible(node) && nodeMatchesText(node, "忽略此网络", "Forget This Network", "自动加入", "Auto-Join", "IP 地址", "IP Address")
	})
}

func childVisibleText(node contracts.UINode, values ...string) bool {
	// The Wi-Fi accessory button is structurally present even when XCTest marks
	// the transparent accessory hit area invisible. Selection/admission still
	// proves visibility before input; dropping it here would make the connected
	// network undiscoverable.
	if node.Role == nil || *node.Role != "button" {
		return false
	}
	for _, value := range values {
		if node.Text == value {
			return true
		}
		if node.Label != nil && *node.Label == value {
			return true
		}
	}
	return false
}

func selectorVisible(page providers.RawObservation, selector any) bool {
	objects, ok := selector.(map[string]any)
	if !ok {
		return false
	}
	if objects["kind"] == "or" {
		locators, _ := objects["locators"].([]any)
		for _, locator := range locators {
			if child, ok := locator.(map[string]any); ok && selectorVisible(page, child) {
				return true
			}
		}
		return false
	}
	if objects["kind"] == "and" {
		locators, _ := objects["locators"].([]any)
		if len(locators) == 0 {
			return false
		}
		for _, locator := range locators {
			child, ok := locator.(map[string]any)
			if !ok || !selectorVisible(page, child) {
				return false
			}
		}
		return true
	}
	if objects["kind"] == "filter" {
		locator, ok := objects["locator"].(map[string]any)
		if !ok {
			return false
		}
		hasText, _ := objects["hasText"].(string)
		return anyNode(page, func(node contracts.UINode) bool {
			return simpleSelectorMatches(node, locator) && (hasText == "" || nodeSubtreeMatchesText(node, hasText))
		})
	}
	return anyNode(page, func(node contracts.UINode) bool {
		return simpleSelectorMatches(node, objects)
	})
}

func simpleSelectorMatches(node contracts.UINode, selector map[string]any) bool {
	if !nodeVisible(node) {
		return false
	}
	if enabled, ok := selector["enabled"].(bool); ok && node.Enabled != enabled {
		return false
	}
	if role, ok := selector["role"].(string); ok {
		if node.Role == nil || *node.Role != role {
			return false
		}
	}
	if id, ok := selector["id"].(string); ok && node.ID != id {
		return false
	}
	if text, ok := selector["text"].(string); ok && node.Text != text {
		return false
	}
	return true
}

func readProxyUIState(page providers.RawObservation) (proxyUIState, bool) {
	nodes := flattenTree(page.Tree)
	state := proxyUIState{}
	modeRows := 0
	host := ""
	port := ""
	for _, node := range nodes {
		if !nodeVisible(node) || node.Role == nil || *node.Role != "cell" {
			continue
		}
		if (subtreeHasExactText(node, "关闭", "Off") || subtreeHasExactText(node, "自动", "Auto") || subtreeHasExactText(node, "手动", "Manual")) && !hasCellDescendant(node) {
			// The editor owns one terminal row per mode. Counting a container
			// cell as well would let the network detail's Configure Proxy row
			// masquerade as a second mode row.
			modeRows++
		}
	}
	state.Off = modeRowSelected(nodes, "关闭", "Off")
	state.Auto = modeRowSelected(nodes, "自动", "Auto")
	state.Manual = modeRowSelected(nodes, "手动", "Manual")
	host = editableValueForLabel(page.Tree, "服务器", "Server")
	port = editableValueForLabel(page.Tree, "端口", "Port")
	if host == "" || port == "" {
		for _, node := range nodes {
			if !nodeVisible(node) {
				continue
			}
			if editable, placeholder := editableText(node); editable {
				if host == "" && (placeholder == "服务器" || placeholder == "Server") {
					host = node.Text
				}
				if port == "" && (placeholder == "端口" || placeholder == "Port") {
					port = node.Text
				}
			}
		}
	}
	if modeRows < 2 {
		return proxyUIState{}, false
	}
	state.Host = host
	state.Port = port
	state.ModeVisible = state.Off || state.Auto || state.Manual
	state.Configured = state.Manual && host != "" && port != ""
	return state, true
}

func subtreeHasExactText(node contracts.UINode, values ...string) bool {
	for _, child := range flattenTree(append([]contracts.UINode{node}, node.Children...)) {
		text := child.Text
		if child.Label != nil && text == "" {
			text = *child.Label
		}
		for _, value := range values {
			if text == value {
				return true
			}
		}
	}
	return false
}

func hasCellDescendant(node contracts.UINode) bool {
	for _, child := range flattenTree(node.Children) {
		if child.Role != nil && *child.Role == "cell" {
			return true
		}
	}
	return false
}

func subtreeSelectedOrChecked(node contracts.UINode) bool {
	for _, child := range flattenTree(append([]contracts.UINode{node}, node.Children...)) {
		if child.Selected != nil && *child.Selected || child.Checked != nil && *child.Checked {
			return true
		}
	}
	return false
}

// modeRowSelected interprets the checked/selected state of one proxy-mode row.
// iOS may pin that state on the cell, on a child control, or expose only the
// same checkmark accessory used in the Wi-Fi network list.
func modeRowSelected(nodes []contracts.UINode, zh, en string) bool {
	for _, node := range nodes {
		if node.Role == nil || *node.Role != "cell" || !subtreeHasExactText(node, zh, en) {
			continue
		}
		if subtreeSelectedOrChecked(node) || hasCheckmarkDescendant(node) {
			return true
		}
	}
	for _, node := range nodes {
		text := node.Text
		if node.Label != nil && text == "" {
			text = *node.Label
		}
		if text != zh && text != en {
			continue
		}
		if node.Selected != nil && *node.Selected || node.Checked != nil && *node.Checked || hasCheckmarkDescendant(node) {
			return true
		}
	}
	return false
}

func hasCheckmarkDescendant(node contracts.UINode) bool {
	for _, child := range flattenTree(node.Children) {
		if child.ID == "checkmark" || child.Text == "已选择" || (child.Label != nil && *child.Label == "已选择") {
			return true
		}
	}
	return false
}

// editableValueForLabel reads the input sibling inside a Settings table cell.
// iOS often leaves the text field unlabeled and exposes "服务器"/"端口" only as
// the sibling static text.
func editableValueForLabel(nodes []contracts.UINode, labels ...string) string {
	for _, node := range flattenTree(nodes) {
		if node.Role == nil || *node.Role != "cell" || !nodeSubtreeMatchesText(node, labels...) {
			continue
		}
		for _, child := range flattenTree(node.Children) {
			if child.Editable != nil && *child.Editable {
				return child.Text
			}
		}
	}
	return ""
}

// readProxyDetailSummary reads the network detail row "配置代理 <mode>". After
// Save iOS normally returns to that page; this summary is the durable evidence
// because the edit page no longer exists.
func readProxyDetailSummary(page providers.RawObservation) (proxyUIState, bool) {
	cell, ok := configureProxyCell(page)
	if !ok {
		return proxyUIState{}, false
	}
	state := proxyUIState{ModeVisible: true}
	// The mode caption is the same virtualized static text as the row label:
	// visible=false in the a11y tree even when fully rendered. Identity comes
	// from the owning cell (matched above); visibility of the caption itself
	// plays no role in admission.
	for _, child := range flattenTree(cell.Children) {
		text := child.Text
		if child.Label != nil && text == "" {
			text = *child.Label
		}
		switch text {
		case "关闭", "Off":
			state.Off = true
		case "手动", "Manual":
			state.Manual = true
		}
	}
	if state.Off || state.Manual {
		return state, true
	}
	return proxyUIState{}, false
}

func editableText(node contracts.UINode) (bool, string) {
	if node.Editable == nil || !*node.Editable {
		return false, ""
	}
	placeholder := ""
	if node.Placeholder != nil {
		placeholder = *node.Placeholder
	}
	if placeholder == "" && node.Label != nil {
		placeholder = *node.Label
	}
	return true, placeholder
}
