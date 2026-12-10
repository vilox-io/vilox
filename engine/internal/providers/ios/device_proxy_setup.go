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
	if err := p.tapSettings(ctx, device, nextSequence, "open-network-detail", detail, 10*time.Second); err != nil {
		return err
	}
	page, err = p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	if !networkDetailVisible(page) {
		return errors.New("IOS_WIFI_NETWORK_DETAIL_UNAVAILABLE")
	}
	configure := configureProxySelector()
	// The network detail table virtualizes its lower rows and iOS may expose
	// their static text before the owning cell is actually visible. Target the
	// cell and let scrollUntil prove the row itself is visible; checking the
	// text here would mistake the collapsed offscreen row for an actionable one.
	if err := p.scrollSettingsUntil(ctx, device, nextSequence, "reveal-configure-proxy", configure, 12*time.Second); err != nil {
		return err
	}
	page, err = p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	if !selectorVisible(page, configure) {
		return errors.New("IOS_CONFIGURE_PROXY_UNAVAILABLE")
	}
	if err := p.tapSettings(ctx, device, nextSequence, "open-configure-proxy", configure, 10*time.Second); err != nil {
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

func (p *Provider) typeSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, text string, timeout time.Duration) error {
	return p.actSettings(ctx, device, nextSequence, stage, selector, map[string]any{"kind": "type", "text": text, "mode": "replace"}, map[string]any{"kind": "valueEquals", "value": text}, timeout)
}

func (p *Provider) scrollSettingsUntil(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, timeout time.Duration) error {
	action := map[string]any{"kind": "scrollUntil", "until": selector, "direction": "up", "maxSwipes": int64(6)}
	return p.actSettings(ctx, device, nextSequence, stage, nil, action, nil, timeout)
}

func (p *Provider) actSettings(ctx context.Context, device contracts.Device, nextSequence func(string) (string, error), stage string, selector any, action map[string]any, verify map[string]any, timeout time.Duration) error {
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
	if selector != nil {
		params["target"] = map[string]any{"selector": selector}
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
	return textOrIDSelector("", "button", "存储", "Save")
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
	if err := p.tapSettings(ctx, device, nextSequence, "save-proxy", saveProxySelector(), 8*time.Second); err != nil {
		return err
	}
	page, err := p.observeSettings(ctx, device)
	if err != nil {
		return err
	}
	// iOS usually pops back to the network detail page after Save. Verify the
	// summary row there instead of assuming the editor is still foreground; when
	// a version keeps the editor open, its complete mode/input state is equally
	// acceptable evidence.
	if state, ok := readProxyUIState(page); ok {
		if desired.Off && state.Off {
			return nil
		}
		if !desired.Off && state.Manual && proxyEndpointMatches(state, desired.Host, desired.Port) {
			return nil
		}
	}
	if !networkDetailVisible(page) {
		return errors.New("IOS_PROXY_WRITE_UNVERIFIED")
	}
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
		if node.ID == "com.apple.settings.wifi" {
			return true
		}
		return (*node.Role == "cell" || *node.Role == "button") && nodeMatchesText(node, "无线局域网", "Wi-Fi")
	})
}

func settingsWiFiListVisible(page providers.RawObservation) bool {
	return anyNode(page, func(node contracts.UINode) bool {
		return nodeVisible(node) && node.Role != nil && *node.Role == "switch" && nodeMatchesText(node, "无线局域网", "Wi-Fi")
	})
}

func connectedNetworkDetailEntry(page providers.RawObservation) any {
	nodes := flattenTree(page.Tree)
	for _, node := range nodes {
		if !nodeVisible(node) || node.Role == nil || *node.Role != "cell" || node.Selected == nil || !*node.Selected {
			continue
		}
		for _, child := range flattenTree(node.Children) {
			if childVisibleText(child, "更多信息", "More Info") {
				selectedCell := map[string]any{"kind": "and", "locators": []any{
					map[string]any{"role": "cell"},
					map[string]any{"selected": true},
				}}
				accessoryText := child.Text
				if accessoryText == "" && child.Label != nil {
					accessoryText = *child.Label
				}
				return map[string]any{"kind": "descendant", "ancestor": selectedCell, "locator": map[string]any{"kind": "or", "locators": []any{
					map[string]any{"role": "button", "text": accessoryText, "enabled": true},
					map[string]any{"role": "button", "label": accessoryText, "enabled": true},
				}}}
			}
		}
	}
	return nil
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
	for _, node := range flattenTree(page.Tree) {
		if node.Role == nil || *node.Role != "cell" || !nodeSubtreeMatchesText(node, "配置代理", "Configure Proxy") {
			continue
		}
		state := proxyUIState{ModeVisible: true}
		for _, child := range flattenTree(node.Children) {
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
