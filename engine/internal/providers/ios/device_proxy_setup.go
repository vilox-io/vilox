package ios

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

const settingsApp = "com.apple.Preferences"

type proxyUIState struct {
	Configured  bool
	Host        string
	Port        string
	Off         bool
	Auto        bool
	Manual      bool
	ModeVisible bool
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
	if device.SessionID == "" {
		return errors.New("IOS_PROXY_DEVICE_NOT_PREPARED")
	}
	identity, err := p.proxyIdentity(device)
	if err != nil {
		return err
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
	page, err := p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	// iOS Settings remembers the user's last location. A previous capture or a
	// manual visit can leave the device already inside a network detail page
	// or even the proxy editor. That detail page carries no machine-readable
	// SSID proof that it belongs to the currently connected network, so it
	// cannot be trusted as a capture entry. Deterministically navigate back
	// to the Wi-Fi list first, then re-enter through the selected network's
	// detail accessory — the only proof chain available.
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
		if err := p.tapSettings(ctx, device, nextSequence, "open-wifi", wifiRowSelector(), 10*time.Second); err != nil {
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
	detail := connectedNetworkDetailEntry(page)
	if detail == nil {
		return errors.New("IOS_WIFI_DETAIL_ENTRY_UNAVAILABLE")
	}
	if err := p.tapSettingsAtPoint(ctx, device, nextSequence, "open-network-detail", detail, 10*time.Second); err != nil {
		return err
	}
	page, err = p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	if !networkDetailVisible(page) {
		return errors.New("IOS_WIFI_NETWORK_DETAIL_UNAVAILABLE")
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
	current, ok := readProxyUIState(page)
	if !ok {
		return errors.New("IOS_PROXY_PAGE_UNAVAILABLE")
	}
	if current.Auto {
		return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
	}
	if !current.Off && !current.Manual {
		return errors.New("IOS_PROXY_MODE_STATE_UNAVAILABLE")
	}
	if !current.ModeVisible {
		if clear {
			return errors.New("IOS_PROXY_MODE_STATE_UNAVAILABLE")
		}
		// Manual rows do not always expose a machine-readable checkmark. When
		// fields are present, Manual is the only mode that can own them; treat
		// those fields as stronger evidence than a missing selected fact.
		if current.Host != "" || current.Port != "" {
			current.Manual = true
		} else {
			return errors.New("IOS_PROXY_MODE_STATE_UNAVAILABLE")
		}
	}
	if clear {
		return p.clearOwnedProxyUIState(ctx, device, nextSequence, identity, current, desired)
	}
	return p.setOwnedProxyUIState(ctx, device, nextSequence, identity, current, desired)
}

func proxyEndpointMatches(state proxyUIState, host, port string) bool {
	return state.Host == host && state.Port == port
}

func proxyStateMatchesCurrent(state deviceProxyState, current proxyUIState) bool {
	return current.Manual && proxyEndpointMatches(current, state.WrittenHost, state.WrittenPort)
}

func (p *Provider) setOwnedProxyUIState(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), identity string, current, desired proxyUIState) error {
	return p.setOwnedProxyUIStateWithWriter(ctx, device, nextSequence, identity, current, desired, p.writeProxyUIState)
}

func (p *Provider) setOwnedProxyUIStateWithWriter(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), identity string, current, desired proxyUIState, write func(context.Context, contracts.Device, func(string) (string, error), proxyUIState) error) error {
	state, hadState := p.loadProxyState(identity)
	if hadState && proxyStateMatchesCurrent(state, current) {
		if proxyEndpointMatches(current, desired.Host, desired.Port) {
			return nil
		}
		return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
	}
	exact := current.Manual && proxyEndpointMatches(current, desired.Host, desired.Port)
	if exact && !hadState {
		// A matching endpoint without ownership proof is user-owned. Capture may
		// consume it, but teardown must not turn it off.
		return nil
	}
	if exact {
		if err := p.deleteProxyState(identity); err != nil {
			return err
		}
		return nil
	}
	if hadState {
		if err := p.deleteProxyState(identity); err != nil {
			return err
		}
	}
	if !manualProxyWriteAllowed(current, desired) {
		return errors.New("IOS_PROXY_USER_CONFIGURATION_PRESENT")
	}
	original := deviceProxyState{
		OriginalMode: "manual",
		OriginalHost: current.Host,
		OriginalPort: current.Port,
		WrittenHost:  desired.Host,
		WrittenPort:  desired.Port,
	}
	if current.Off {
		original.OriginalMode = "off"
	}
	writeErr := write(ctx, device, nextSequence, desired)
	if writeErr != nil {
		rollback := proxyUIState{Configured: true, Manual: true, Host: current.Host, Port: current.Port}
		if current.Off {
			rollback = proxyUIState{Off: true}
		}
		if rollback.Off || rollback.Host != "" && rollback.Port != "" {
			rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			rollbackErr := write(rollbackCtx, device, nextSequence, rollback)
			cancel()
			if rollbackErr != nil {
				return errors.Join(writeErr, fmt.Errorf("IOS_PROXY_ROLLBACK_FAILED: %w", rollbackErr))
			}
		}
		// Ownership is recorded only after the device write is proven. A crash
		// between writing and recording can leave an unclaimed endpoint, which
		// is deliberately preserved as potentially user-owned rather than
		// erased by a later teardown.
		return writeErr
	}
	return p.saveProxyState(identity, original)
}

func (p *Provider) clearOwnedProxyUIState(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), identity string, current, desired proxyUIState) error {
	return p.clearOwnedProxyUIStateWithWriter(ctx, device, nextSequence, identity, current, desired, p.writeProxyUIState)
}

func (p *Provider) clearOwnedProxyUIStateWithWriter(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), identity string, current, desired proxyUIState, write func(context.Context, contracts.Device, func(string) (string, error), proxyUIState) error) error {
	state, hadState := p.loadProxyState(identity)
	if !hadState {
		// An exact Manual endpoint without the ownership record is ambiguous in
		// iOS Settings. Failing closed preserves a pre-existing user endpoint;
		// unlike Android, an orphan cannot be reduced to one global settings
		// string and a port allocation.
		return nil
	}
	if !proxyEndpointMatches(desired, state.WrittenHost, state.WrittenPort) {
		// This stop belongs to another capture allocation. Never use it to
		// erase or restore state owned by a different listener.
		return nil
	}
	if !current.Manual || !proxyStateMatchesCurrent(state, current) {
		// Either capture was already turned off or the user changed the fields
		// during capture. Both are newer device facts; consume only the stale
		// ownership record.
		return p.deleteProxyState(identity)
	}
	restore := proxyUIState{Configured: true, Manual: true, Host: state.OriginalHost, Port: state.OriginalPort}
	if state.OriginalMode == "off" {
		restore = proxyUIState{Off: true}
	} else if state.OriginalHost == "" || state.OriginalPort == "" {
		// iOS does not reliably distinguish "Manual with empty fields" from
		// Off in the edit page once the proxy is later rewritten. Do not invent
		// a user value: keep the ownership record and fail closed so the next
		// lifecycle can surface this instead of silently choosing Off/Manual.
		return errors.New("IOS_PROXY_ORIGINAL_STATE_UNSUPPORTED")
	}
	if err := write(ctx, device, nextSequence, restore); err != nil {
		// Keep the ownership record when the restore could not be proven; the
		// next capture lifecycle can still recognise and retry it.
		return err
	}
	return p.deleteProxyState(identity)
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
	sequence, err := nextSequence(device.DeviceID)
	if err != nil {
		return err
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
	reply, err := p.Registry.ExecuteDiagnostic(ctx, device, contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "ios-proxy-" + stage + "-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          params,
		TimeoutMs:       timeout.Milliseconds(),
	})
	if err != nil {
		return err
	}
	if err := completedReply(reply, "IOS_PROXY_STEP_FAILED"); err != nil {
		return fmt.Errorf("%w: %s", err, stage)
	}
	return nil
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

func (p *Provider) writeProxyUIState(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), desired proxyUIState) error {
	if desired.Off {
		if err := p.tapSettings(ctx, device, nextSequence, "select-proxy-off", offProxySelector(), 8*time.Second); err != nil {
			return err
		}
	} else {
		// Initial setup is already on Manual when the user owns an endpoint;
		// tapping the row again is harmless but unnecessary. Restore is the
		// reverse direction (often from Off) and must make the mode explicit.
		if desired.Manual {
			if err := p.tapSettings(ctx, device, nextSequence, "select-proxy-manual", manualProxySelector(), 8*time.Second); err != nil {
				return err
			}
		}
		if err := p.typeSettings(ctx, device, nextSequence, "type-proxy-host", serverFieldSelector(), desired.Host, 8*time.Second); err != nil {
			return err
		}
		if err := p.typeSettings(ctx, device, nextSequence, "type-proxy-port", portFieldSelector(), desired.Port, 8*time.Second); err != nil {
			return err
		}
	}
	// The runner's completed reply only proves the tap was delivered. iOS
	// animates the editor away after Save, so admission must wait until the
	// editor's own 保存 button is actually gone before the detail page can
	// be trusted as the post-write evidence source.
	saveVerify := map[string]any{"kind": "gone", "selector": map[string]any{"kind": "or", "locators": []any{
		map[string]any{"role": "button", "text": "保存"},
		map[string]any{"role": "button", "text": "存储"},
		map[string]any{"role": "button", "text": "Save"},
	}}}
	if err := p.actSettings(ctx, device, nextSequence, "save-proxy", saveProxySelector(), map[string]any{"kind": "tap"}, saveVerify, 8*time.Second); err != nil {
		return err
	}
	page, err := p.observeSettings(ctx, device)
	if err != nil {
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
	if desired.Off && summary.Off {
		return nil
	}
	if !desired.Off && summary.Manual {
		return nil
	}
	return errors.New("IOS_PROXY_NOT_APPLIED")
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
	return anyNode(page, func(node contracts.UINode) bool {
		if !nodeVisible(node) || node.Role == nil {
			return false
		}
		// The Wi-Fi detail page's BackButton carries the destination title
		// "无线局域网" — a loose text match here would misidentify that page as
		// the root and skip the deterministic back navigation. Only the stable
		// Settings row id is proof of the root list.
		return node.ID == "com.apple.settings.wifi"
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

// connectedNetworkDetailEntry returns the centre of the connected network's
// detail accessory in capture pixels. iOS 26 exposes the ⓘ button with
// enabled=true but visible=false because XCTest marks the transparent hit
// area invisible; routing the tap through the runner's point lane bypasses
// that hit-test gate, while a selector tap would never land. The a11y bounds
// and the runner point transform share the same physical-pixel space, so no
// scaling is needed here.
func connectedNetworkDetailEntry(page providers.RawObservation) []float64 {
	nodes := flattenTree(page.Tree)
	for _, node := range nodes {
		if !nodeVisible(node) || node.Role == nil || *node.Role != "cell" || node.Selected == nil || !*node.Selected {
			continue
		}
		for _, child := range flattenTree(node.Children) {
			if childVisibleText(child, "更多信息", "More Info") {
				if len(child.Bounds) != 4 {
					return nil
				}
				if child.Bounds[2]-child.Bounds[0] <= 0 || child.Bounds[3]-child.Bounds[1] <= 0 {
					return nil
				}
				x := float64(child.Bounds[0]+child.Bounds[2]) / 2
				y := float64(child.Bounds[1]+child.Bounds[3]) / 2
				return []float64{x, y}
			}
		}
	}
	return nil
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

// configureProxyCellBounds returns the 配置代理 cell frame in capture pixels.
// Frames below the viewport collapse to zero height at y == screen height,
// which the caller uses as a "not yet rendered" signal rather than a point.
func configureProxyCellBounds(page providers.RawObservation) []int64 {
	node, ok := configureProxyCell(page)
	if !ok {
		return nil
	}
	if len(node.Bounds) != 4 {
		return nil
	}
	return node.Bounds
}

// referenceRowHeight reads the height of the tallest fully rendered cell in
// the same table as the 配置代理 row. Clipped rows pressed against the viewport
// edge are shorter than their fully rendered siblings, so this height is the
// admission reference for "the row is complete, not a strip". Zero when no
// sibling row is yet measurable.
func referenceRowHeight(page providers.RawObservation) int64 {
	var tallest int64
	for _, node := range flattenTree(page.Tree) {
		if node.Role == nil || *node.Role != "cell" {
			continue
		}
		if len(node.Bounds) != 4 {
			continue
		}
		height := node.Bounds[3] - node.Bounds[1]
		if height > tallest {
			tallest = height
		}
	}
	return tallest
}

// configureProxyLabelFullyVisible reports whether the static text carrying
// 配置代理/Configure Proxy inside the row is itself a complete frame strictly
// inside the viewport. The label is independent evidence: when XCTest clips
// the row at the screen edge, the inner label is also clipped or collapsed,
// so requiring its frame to be strictly inside the viewport rejects strips
// that happen to report a full cell frame.
func configureProxyLabelFullyVisible(page providers.RawObservation, screenWidth, screenHeight int64) bool {
	cell, ok := configureProxyCell(page)
	if !ok {
		return false
	}
	for _, child := range flattenTree(cell.Children) {
		text := child.Text
		if child.Label != nil && text == "" {
			text = *child.Label
		}
		if text != "配置代理" && text != "Configure Proxy" {
			continue
		}
		if len(child.Bounds) != 4 {
			return false
		}
		left, top, right, bottom := child.Bounds[0], child.Bounds[1], child.Bounds[2], child.Bounds[3]
		if right-left <= 0 || bottom-top <= 0 {
			return false
		}
		return left >= 0 && right <= screenWidth && top >= 0 && bottom < screenHeight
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

// revealConfigureProxy scrolls the network detail table until the 配置代理
// cell is fully rendered inside the viewport, returning its centre in capture
// pixels. scrollUntil cannot drive this loop because the row's hit area stays
// invisible to XCTest even once fully rendered, so the until selector never
// fires. A fixed swipe cadence with re-observed bounds is the deterministic
// remainder.
//
// XCTest clips partially rendered rows at the viewport edge: real device
// evidence captured a tap at y=2526.5 against a viewport height of 2532,
// meaning the row had been clipped to an 11 px strip pressed against the
// bottom edge — iOS routed that point to the Home indicator instead of the
// row. A clipped row passes a naive "inside the viewport" check because both
// its bounds and its centre technically satisfy it. Admission therefore
// requires three independent geometric facts, all derived from the live
// evidence rather than device constants:
//
//  1. The row's frame must be strictly inside the viewport (bottom <
//     screenHeight, not <=), so a clipped strip pressed against the edge
//     is rejected.
//  2. The row's height must match the height of other fully rendered rows
//     in the same table. A clipped row is shorter than its siblings and
//     cannot masquerade as a complete cell.
//  3. The 配置代理 label inside the row must itself be fully inside the
//     viewport. The label's frame is independent evidence that the cell
//     really rendered its contents; a clipped or partially materialized
//     row may report a complete frame while its inner text is still
//     zero-area or offscreen.
//  4. The row's centre must be inside the viewport, which is implied by
//     (1) plus (2) but kept as a final consistency check.
//
// Even a fully rendered row is not enough on its own. After a swipe the
// table keeps animating: real device evidence captured an admitted frame
// where the row's centre was y=2153, but by the time the tap landed the row
// had settled at y=2239 — 86 px lower — and the tap hit empty space above
// the row. Admission therefore requires the row's frame to be identical
// across two consecutive observations before its centre is trusted as a
// tap target. This is not a retry loop: it is the geometric-stability
// evidence that distinguishes a settled row from a still-animating one,
// and it terminates with IOS_CONFIGURE_PROXY_SCROLL_NO_PROGRESS the moment
// a swipe stops moving the row at all.
func (p *Provider) revealConfigureProxy(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), page providers.RawObservation) ([]float64, error) {
	screenHeight := int64(0)
	screenWidth := int64(0)
	if len(page.Tree) > 0 && len(page.Tree[0].Bounds) == 4 {
		screenWidth = page.Tree[0].Bounds[2]
		screenHeight = page.Tree[0].Bounds[3]
	}
	if screenHeight == 0 {
		return nil, errors.New("IOS_VIEWPORT_HEIGHT_UNAVAILABLE")
	}
	current := page
	var lastBounds []int64
	var stableBounds []int64
	for attempt := 0; attempt < 6; attempt++ {
		bounds := configureProxyCellBounds(current)
		if bounds != nil {
			left, top, right, bottom := bounds[0], bounds[1], bounds[2], bounds[3]
			width, height := right-left, bottom-top
			fullHeight := referenceRowHeight(current)
			admitted := width > 0 && height > 0 &&
				left >= 0 && right <= screenWidth &&
				top >= 0 && bottom < screenHeight &&
				fullHeight > 0 && height == fullHeight &&
				configureProxyLabelFullyVisible(current, screenWidth, screenHeight)
			if admitted {
				if stableBounds != nil &&
					bounds[0] == stableBounds[0] && bounds[1] == stableBounds[1] &&
					bounds[2] == stableBounds[2] && bounds[3] == stableBounds[3] {
					x := float64(left+right) / 2
					y := float64(top+bottom) / 2
					if x >= 0 && x < float64(screenWidth) && y >= 0 && y < float64(screenHeight) {
						return []float64{x, y}, nil
					}
				}
				// First admitted frame — record and re-observe once to prove
				// the row has stopped moving before its centre is trusted.
				// A single extra observe is not a retry: it is the stability
				// evidence required before input.
				stableBounds = append([]int64(nil), bounds...)
				next, err := p.observeSettings(ctx, device)
				if err != nil {
					return nil, err
				}
				current = next
				continue
			}
			stableBounds = nil
			if lastBounds != nil && bounds[0] == lastBounds[0] && bounds[1] == lastBounds[1] &&
				bounds[2] == lastBounds[2] && bounds[3] == lastBounds[3] {
				return nil, errors.New("IOS_CONFIGURE_PROXY_SCROLL_NO_PROGRESS")
			}
			lastBounds = bounds
		}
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
