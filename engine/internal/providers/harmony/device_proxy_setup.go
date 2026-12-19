package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"log/slog"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// HarmonyOS exposes no shell or param command that writes the WLAN proxy of a
// saved network. The only write path is the Settings UI, and the Vilox
// executor already holds the UiTest capability that can drive it. This file
// automates that path so capture works on an unmodified third-party App: the
// proxy is filled in the system WLAN settings, transparent to the App under
// test.
//
// Navigation is semantic, not coordinate-fixed: every step reads the live UI
// tree and locates nodes by their stable accessibility id or text, so a
// different resolution or language does not break the flow. Coordinates are
// only ever derived from a located node's own bounds, never hard-coded.
//
// The proxy configuration page is a deterministic state machine: selecting
// "Manual" reveals the host/port inputs, selecting "None" removes them. Text
// entry replaces whatever a field holds: the primitive sequence clicks to
// focus, CTRL+A selects the current value, and the focused `text` primitive
// overwrites the selection. The entered values are read back off the tree
// before saving, so a corrupt entry is never committed as the device proxy.

const (
	settingsAppID         = "com.huawei.hmos.settings"
	proxyRowIDSuffix      = "wifi_setup_proxy_entry"
	disconnectRowIDSuffix = "ap_wifi_disconnect"
	hostnameInputID       = "wifi_proxy_hostname"
	portInputID           = "wifi_proxy_port"
	saveButtonID          = "key_save_button"
	proxyModeManualID     = "key_proxy_option_manual"
	proxyModeNoneID       = "key_proxy_option_none"
	wifiEntryID           = "wifi_entry.title"
	availableWlanIDPart   = "AvailableWlan"
	wlanRowSSIDIDSuffix   = ".title"
	wlanRowDespIDSuffix   = ".desp"
	wlanDetailTitleID     = "wifi_config_menu.title_id"
	settingsScanTimeout   = 30 * time.Second
	wlanProxyTimeout      = 3 * time.Minute
)

// Settings copy is localized with the system language while accessibility ids
// are part of the OS build contract, so every navigation anchor prefers a
// stable id. Text is only ever a fallback, and every text anchor is a
// candidate set across the locales Vilox supports rather than one hard-coded
// language: the same semantic control reads "Manual" on an en build and
// "手动" on a zh-Hans build, and neither spelling may assume the other.
// Adding a locale means extending these sets, never branching the flow.
var (
	// proxyModeManualTexts / proxyModeNoneTexts caption the two proxy-mode
	// columns on the proxy configuration page.
	proxyModeManualTexts = []string{"Manual", "手动"}
	proxyModeNoneTexts   = []string{"None", "无"}
	// connectedDespTexts is the status caption of the connected network row
	// in the WLAN list ("已连接" / "Connected"). It is the fallback that
	// distinguishes the connected row when the row id ordering does not.
	connectedDespTexts = []string{"Connected", "已连接"}
	// proxySaveTexts captions the proxy page's save button.
	proxySaveTexts = []string{"Save", "保存"}
	// wlanEntryTexts captions the WLAN entry row on the Settings home page,
	// whose Latin-alphabet id and caption both read "WLAN" even on a zh-Hans
	// build; the set exists so a build that localizes the caption still
	// resolves, not because the caption is expected to change.
	wlanEntryTexts = []string{"WLAN"}
)

func textMatchesAny(text string, candidates []string) bool {
	for _, candidate := range candidates {
		if text == candidate {
			return true
		}
	}
	return false
}

func findByAnyText(nodes []wlanNode, candidates []string) []wlanNode {
	var out []wlanNode
	for _, n := range nodes {
		if textMatchesAny(n.text, candidates) {
			out = append(out, n)
		}
	}
	return out
}

// wlanNode is the subset of UI node facts the proxy flow navigates on.
type wlanNode struct {
	id        string
	text      string
	class     string
	bounds    []int64
	parentIDs []string
	clickable bool
	checked   bool
	// subtreeChecked reports whether this node or any descendant is checked.
	// HarmonyOS does not pin the selected state of a radio column to one node
	// kind: on the phone build the mode Column itself carries checked, while
	// on the emulator build the Column reads false and the checked Checkbox
	// sits several levels below it. The selected-mode test reads this field
	// so the column is recognized on either build, while `checked` keeps its
	// own-node meaning for everything else.
	subtreeChecked bool
	editable       bool
}

func (n wlanNode) center() (int64, int64) {
	if len(n.bounds) != 4 {
		return 0, 0
	}
	return (n.bounds[0] + n.bounds[2]) / 2, (n.bounds[1] + n.bounds[3]) / 2
}

func findByText(nodes []wlanNode, text string) []wlanNode {
	var out []wlanNode
	for _, n := range nodes {
		if n.text == text {
			out = append(out, n)
		}
	}
	return out
}

func findClickableIDSuffix(nodes []wlanNode, suffix string) *wlanNode {
	for i := range nodes {
		if nodes[i].clickable && strings.HasSuffix(nodes[i].id, suffix) {
			return &nodes[i]
		}
	}
	return nil
}

// findClickableExactID locates the clickable node whose id matches exactly.
// The WLAN entry row uses this because its id "wifi_entry" is a strict prefix
// of its children ("wifi_entry.title", "wifi_entry.icon"), so a suffix search
// would land on the non-clickable caption instead of the row.
func findClickableExactID(nodes []wlanNode, id string) *wlanNode {
	for i := range nodes {
		if nodes[i].clickable && nodes[i].id == id {
			return &nodes[i]
		}
	}
	return nil
}

func findInput(nodes []wlanNode, idFragment string) *wlanNode {
	for i := range nodes {
		// HarmonyOS accessibility does not expose the editable flag on text
		// inputs, so the inputs are located by control type and stable id. Newer
		// system builds leave the input's own id empty and put the stable key on
		// the enclosing label row instead.
		if nodes[i].class == "TextInput" && strings.Contains(nodes[i].id, idFragment) {
			return &nodes[i]
		}
		if nodes[i].class == "TextInput" {
			for _, parentID := range nodes[i].parentIDs {
				if strings.Contains(parentID, idFragment) {
					return &nodes[i]
				}
			}
		}
	}
	return nil
}

// hdcLayoutNode mirrors one node of the `uitest dumpLayout` JSON document. All
// attribute values are strings; bounds uses the "[x0,y0][x1,y1]" spelling.
type hdcLayoutNode struct {
	Attributes map[string]string `json:"attributes"`
	Children   []hdcLayoutNode   `json:"children"`
}

func hdcBounds(raw string) []int64 {
	var vals []int64
	spaced := strings.NewReplacer("[", " ", "]", " ", ",", " ").Replace(raw)
	for _, part := range strings.Fields(spaced) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		number, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil
		}
		vals = append(vals, number)
	}
	if len(vals) != 4 {
		return nil
	}
	return vals
}

func flattenHdcTree(root hdcLayoutNode) []wlanNode {
	out := []wlanNode{}
	var visit func(node hdcLayoutNode, parentIDs []string) bool
	visit = func(node hdcLayoutNode, parentIDs []string) bool {
		attrs := node.Attributes
		subtree := attrs["checked"] == "true"
		index := len(out)
		out = append(out, wlanNode{
			id:        attrs["id"],
			text:      attrs["text"],
			class:     attrs["type"],
			bounds:    hdcBounds(attrs["bounds"]),
			parentIDs: append([]string(nil), parentIDs...),
			clickable: attrs["clickable"] == "true",
			checked:   attrs["checked"] == "true",
		})
		childParents := append(append([]string(nil), parentIDs...), attrs["id"])
		for _, child := range node.Children {
			if visit(child, childParents) {
				subtree = true
			}
		}
		out[index].subtreeChecked = subtree
		return subtree
	}
	visit(root, nil)
	return out
}

// settingsTree reads the live settings UI tree through the shell `uitest
// dumpLayout` primitive. The Vilox executor cannot read the tree of a system
// application (its observe carries pixels only in that context), while the
// shell channel returns the complete nested tree for the foreground window.
// System configuration drives the OS-owned Settings app rather than the app
// under test, so the deterministic system channel is the correct layer here.
func (p *Provider) settingsTree(ctx context.Context, d contracts.Device) ([]wlanNode, error) {
	// Only the accessibility dump shares the editor's device connection.
	// Sending a whole UI tree through the HDC shell can strand its writer
	// when a foreground operation ends and cancels the dialog watcher.
	release, err := p.acquireLayoutDump(ctx, d)
	if err != nil {
		return nil, err
	}
	return p.dumpSettingsTree(ctx, d, release)
}

func (p *Provider) dumpSettingsTree(ctx context.Context, d contracts.Device, release func()) ([]wlanNode, error) {
	remote := fmt.Sprintf("/data/local/tmp/vilox-settings-tree-%d.json", time.Now().UnixNano())
	const notReady = "HARMONY_SETTINGS_TREE_NOT_READY"
	script := fmt.Sprintf(`umask 077
file=%s
uitest dumpLayout -p "$file" 2>&1 || exit $?
%s || {
    status=$?
    echo %s
    exit "$status"
}`, word(remote), waitForLayoutFile, notReady)
	started := time.Now()
	raw, err := p.runShellScript(ctx, d, script)
	dumped := time.Now()
	release()
	defer func() {
		if _, err := p.shell(context.WithoutCancel(ctx), d, []string{"rm", "-f", remote}); err != nil {
			slog.WarnContext(ctx, "harmony settings layout removal failed", "deviceId", d.DeviceID, "error", err)
		}
	}()
	if err != nil {
		if strings.Contains(string(raw), notReady) {
			return nil, fmt.Errorf("%s: %w", notReady, err)
		}
		// UiTest diagnostics can contain device and network details. Only
		// surface the fixed failure category and elapsed time.
		category := "HARMONY_SETTINGS_DUMP_FAILED"
		message := strings.ToLower(string(raw))
		switch {
		case strings.Contains(message, "timeout"), strings.Contains(message, "timed out"):
			category = "HARMONY_SETTINGS_DUMP_TIMEOUT"
		case strings.Contains(message, "connect"):
			category = "HARMONY_SETTINGS_DUMP_CONNECTION_FAILED"
		}
		return nil, fmt.Errorf("%s after %d ms: %w", category, dumped.Sub(started).Milliseconds(), err)
	}
	raw, err = p.readLayoutFile(ctx, d, remote)
	if err != nil {
		return nil, fmt.Errorf("HARMONY_SETTINGS_TREE_TRANSFER_FAILED: %w", err)
	}
	var root hdcLayoutNode
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("HARMONY_SETTINGS_TREE_INVALID: %w", err)
	}
	nodes := flattenHdcTree(root)
	if time.Since(started) >= time.Second {
		slog.InfoContext(ctx, "harmony slow settings layout", "deviceId", d.DeviceID, "dumpMs", dumped.Sub(started).Milliseconds(), "transferAndParseMs", time.Since(dumped).Milliseconds())
	}
	return nodes, nil
}

// settingsTreeClean dismisses the WLAN offline warning before interpreting the
// Settings page it covers. The warning can appear after a proxy change or on
// entry into an already-proxied network.
func (p *Provider) settingsTreeClean(ctx context.Context, d contracts.Device) ([]wlanNode, error) {
	nodes, err := p.settingsTree(ctx, d)
	if err != nil {
		return nil, err
	}
	for attempts := 0; attempts < 4; attempts++ {
		dismissed, derr := p.dismissOfflineWarning(ctx, d, nodes)
		if derr != nil {
			return nil, derr
		}
		if !dismissed {
			return nodes, nil
		}
		// Give the Settings page time to appear before reading it again.
		if err := sleepCtx(ctx, 1200); err != nil {
			return nil, err
		}
		nodes, err = p.settingsTree(ctx, d)
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("HARMONY_OFFLINE_WARNING_PERSISTENT")
}

func (p *Provider) settingsTap(ctx context.Context, d contracts.Device, x, y int64) error {
	// Coordinate taps operate on the foreground window through the shell
	// uiInput primitive; the executor's act path is unreliable in the system
	// application context where this flow navigates.
	_, err := p.shell(ctx, d, []string{"uitest", "uiInput", "click",
		strconv.FormatInt(x, 10), strconv.FormatInt(y, 10)})
	return err
}

func (p *Provider) settingsTapNode(ctx context.Context, d contracts.Device, n wlanNode) error {
	x, y := n.center()
	return p.settingsTap(ctx, d, x, y)
}

// uiInput drives the shell `uitest uiInput` primitives. Swipe and inputText
// are deterministic coordinate gestures the executor's higher-level act does
// not reliably express on this backend; they operate on the foreground window
// regardless of bundle identity.
func (p *Provider) uiInputSwipe(ctx context.Context, d contracts.Device, fx, fy, tx, ty int64) error {
	_, err := p.shell(ctx, d, []string{"uitest", "uiInput", "swipe",
		strconv.FormatInt(fx, 10), strconv.FormatInt(fy, 10),
		strconv.FormatInt(tx, 10), strconv.FormatInt(ty, 10), "600"})
	return err
}

// fillField enters text into the input whose bounds contain (x,y), replacing
// any existing content. The shell inputText primitive only appends, so a bare
// inputText call corrupts a field that already holds a value. Clicking first
// focuses the field, CTRL+A selects whatever it holds, and the focused `text`
// primitive then overwrites the selection — reliable on empty and filled
// fields alike.
func (p *Provider) fillField(ctx context.Context, d contracts.Device, x, y int64, text string) error {
	if strings.ContainsAny(text, "\x00\n\r") {
		return errors.New("HARMONY_PROXY_VALUE_INVALID")
	}
	if _, err := p.shell(ctx, d, []string{"uitest", "uiInput", "click",
		strconv.FormatInt(x, 10), strconv.FormatInt(y, 10)}); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 400); err != nil {
		return err
	}
	if _, err := p.shell(ctx, d, []string{"uitest", "uiInput", "keyEvent", "2072", "2017"}); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 300); err != nil {
		return err
	}
	_, err := p.shell(ctx, d, []string{"uitest", "uiInput", "text", text})
	return err
}

func (p *Provider) uiInputKeyBack(ctx context.Context, d contracts.Device) error {
	_, err := p.shell(ctx, d, []string{"uitest", "uiInput", "keyEvent", "Back"})
	return err
}

// leaveSettings returns the device to its home screen after the proxy flow,
// including when a draft fails before Save. Settings is the OS configuration surface
// this flow drives, never the operator's destination: leaving it in the
// foreground would hide whatever the user (or a run about to launch its App)
// expects to interact with. Home is the neutral rest state — a run launches
// its own App forward from there, and a manual capture leaves the device on a
// screen the user recognises rather than a foreign settings page.
func (p *Provider) leaveSettings(ctx context.Context, d contracts.Device) {
	ctx = context.WithoutCancel(ctx)
	if err := p.verifyWLANPhone(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony settings exit target unavailable", "error", err)
		return
	}
	if _, err := p.shell(ctx, d, []string{"uitest", "uiInput", "keyEvent", "Home"}); err != nil {
		slog.WarnContext(ctx, "harmony settings home exit failed", "error", err)
	}
}

// DismissSystemDialog answers a declared OS popup through the shell UiTest
// channel rather than the executor's act path. The dialogs this platform
// declares — the WLAN offline warning above all — are sceneboard UIExtension
// overlays: the executor's act read locates a focused window by bundle name,
// which the overlay never provides, so the act path cannot settle there. The
// shell `uitest uiInput click` primitive drives the foreground window
// regardless of bundle identity, which is exactly what answering a system
// overlay requires, and is the same channel this provider already relies on
// to navigate the Settings proxy flow. Detection and button identity stay in
// the orchestrator; this method only lands the tap it was given.
func (p *Provider) DismissSystemDialog(ctx context.Context, d contracts.Device, x, y int64) (bool, error) {
	if _, err := p.shell(ctx, d, []string{"uitest", "uiInput", "click",
		strconv.FormatInt(x, 10), strconv.FormatInt(y, 10)}); err != nil {
		return false, err
	}
	return true, nil
}

// AnswerDeclaredSystemDialogs reads one foreground frame and answers a matching
// dialog while the native lane is busy. Its caller owns the next observation.
func (p *Provider) AnswerDeclaredSystemDialogs(ctx context.Context, d contracts.Device, since time.Time) (bool, error) {
	// Reuse a clear editor inventory from this scan interval only. A blocked
	// action with no new inventory still gets a normal foreground scan.
	p.editorMu.Lock()
	service := p.editorServices[d.DeviceID]
	observed := service != nil && service.lastClearLayout.After(since)
	p.editorMu.Unlock()
	if observed {
		return false, nil
	}
	// An optional dialog scan must not queue ahead of the editor's next
	// readback. An occupied dump slot means this scan has no observation.
	gate := p.layoutDumpGate(d)
	select {
	case gate <- struct{}{}:
	default:
		return false, nil
	}
	nodes, err := p.dumpSettingsTree(ctx, d, func() { <-gate })
	if err != nil {
		return false, err
	}
	return p.dismissOfflineWarning(ctx, d, nodes)
}

func sleepCtx(ctx context.Context, ms int) error {
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// launchSettings brings the Settings application to the foreground. The shell
// `aa start` reaches it once the fully-qualified ability and module names are
// used: the bare implicit form and the unqualified ability name are both
// rejected, but the explicit system component starts cleanly.
func (p *Provider) launchSettings(ctx context.Context, d contracts.Device) error {
	raw, err := p.shell(ctx, d, []string{"aa", "start", "-b", settingsAppID,
		"-a", settingsAppID + ".MainAbility", "-m", "phone_settings"})
	if err != nil {
		return err
	}
	if !strings.Contains(string(raw), "start ability successfully") {
		return errors.New("HARMONY_SETTINGS_LAUNCH_FAILED")
	}
	return nil
}

// awaitSettings polls the tree until the predicate matches or the scan budget
// elapses. This is convergence on an observed terminal fact (the target page
// appearing), not a retry of an unknown-effect operation.
func (p *Provider) awaitSettings(ctx context.Context, d contracts.Device, match func([]wlanNode) bool) ([]wlanNode, error) {
	deadline := time.Now().Add(settingsScanTimeout)
	for {
		nodes, err := p.settingsTreeClean(ctx, d)
		if err == nil && match(nodes) {
			return nodes, nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("HARMONY_SETTINGS_NAVIGATION_FAILED")
		}
		if err := sleepCtx(ctx, 700); err != nil {
			return nil, err
		}
	}
}

// settingsPage classifies where Settings currently is, so navigation resumes
// from the actual state instead of assuming a cold start on the home page.
// Settings reopens into whatever page it was last left on.
//
// Every page is recognized by its language-independent accessibility ids
// first: the detail page by its disconnect row, the proxy page by its mode
// columns and save button, the WLAN list by its available-networks group.
// Text candidates only confirm a page whose ids a given build omits.
func settingsPage(nodes []wlanNode) string {
	// The OHOS 7 proxy editor is a sheet layered over the WLAN list, so the
	// underlying list's nodes remain present in the same tree. Classify the
	// foreground proxy sheet before the background list; otherwise navigation
	// taps a network row underneath instead of backing out of the proxy page.
	if len(proxyModeColumns(nodes, proxyModeManualTexts, proxyModeManualID)) != 0 && len(proxyModeColumns(nodes, proxyModeNoneTexts, proxyModeNoneID)) != 0 {
		return "proxy"
	}
	if findClickableIDSuffix(nodes, disconnectRowIDSuffix) != nil {
		return "detail"
	}
	if findClickableIDSuffix(nodes, proxyRowIDSuffix) != nil {
		return "detail"
	}
	if findConnectedWlanRow(nodes) != nil || findWlanListGroup(nodes) != nil {
		return "wlan_list"
	}
	return "home"
}

// findWlanListGroup locates the available-networks list container, whose id
// carries the stable "AvailableWlan" segment on every locale.
func findWlanListGroup(nodes []wlanNode) *wlanNode {
	for i := range nodes {
		if strings.Contains(nodes[i].id, availableWlanIDPart) {
			return &nodes[i]
		}
	}
	return nil
}

// proxyModeColumns returns the clickable mode containers for one caption set.
// Older builds expose the mode as a clickable Column; OHOS 7 renders the same
// radio row as a clickable Row whose stable id ends in key_proxy_option_manual
// / key_proxy_option_none and whose text can gain selected-state punctuation.
// The id is therefore the primary anchor, with the exact caption retained for
// older builds that do not expose those row ids.
func proxyModeColumns(nodes []wlanNode, candidates []string, idFragment string) []wlanNode {
	var out []wlanNode
	for _, n := range nodes {
		if n.class != "Column" && n.class != "Row" || !n.clickable {
			continue
		}
		if idFragment != "" && strings.Contains(n.id, idFragment) {
			out = append(out, n)
			continue
		}
		if textMatchesAny(n.text, candidates) {
			out = append(out, n)
		}
	}
	return out
}

// wlanRowStatus reads the connected-status caption of one WLAN list row. Each
// row's id is the network key; its title and status children share that id
// with a ".title" / ".desp" suffix. The status child is what distinguishes
// the connected network ("Connected"/"已连接") from a merely saved or open
// one ("加密"/"开放"), independent of the system language.
func wlanRowStatus(nodes []wlanNode, row *wlanNode) (string, string) {
	var title, desp string
	for _, n := range nodes {
		switch n.id {
		case row.id + wlanRowSSIDIDSuffix:
			title = n.text
		case row.id + wlanRowDespIDSuffix:
			desp = n.text
		}
	}
	if title == "" && desp == "" {
		// Some builds expose only a combined “SSID, status” caption.
		if comma := strings.LastIndex(row.text, ","); comma >= 0 {
			title, desp = row.text[:comma], strings.TrimSpace(row.text[comma+1:])
		}
	}
	return title, desp
}

// The status can include a sharing hint, e.g. “已连接 (可碰一碰分享)”.
// Match the status field independently of the user-controlled network name.
func findConnectedWlanRow(nodes []wlanNode) *wlanNode {
	for i := range nodes {
		row := &nodes[i]
		if !row.clickable || row.class != "Row" || !strings.Contains(row.id, availableWlanIDPart) {
			continue
		}
		name, status := wlanRowStatus(nodes, row)
		if name == "" {
			continue
		}
		for _, connected := range connectedDespTexts {
			if status == connected || strings.HasPrefix(status, connected+" (") {
				return row
			}
		}
	}
	return nil
}

func wlanDetailName(nodes []wlanNode) string {
	var name string
	for _, node := range nodes {
		if node.class != "Text" || !strings.HasSuffix(node.id, wlanDetailTitleID) || node.text == "" {
			continue
		}
		if name != "" {
			return ""
		}
		name = node.text
	}
	return name
}

// wlanEntryRow locates the clickable WLAN entry on the Settings home page.
// The clickable target is the "wifi_entry" row itself; its title child
// ("wifi_entry.title") carries the caption but is not the tap target.
func wlanEntryRow(nodes []wlanNode) *wlanNode {
	row := findClickableExactID(nodes, "wifi_entry")
	if row == nil {
		if title := findClickableIDSuffix(nodes, wifiEntryID); title != nil {
			row = title
		} else if labels := findByAnyText(nodes, wlanEntryTexts); len(labels) != 0 {
			label := labels[len(labels)-1]
			row = &label
		}
	}
	return row
}

// A tree captured during the transition after Save can lack every WLAN
// landmark. Wait for an actionable page before navigating or verifying Save.
func (p *Provider) settingsTreeForNavigation(ctx context.Context, d contracts.Device) ([]wlanNode, error) {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return nil, err
	}
	ready := func(current []wlanNode) bool {
		return settingsPage(current) != "home" || wlanEntryRow(current) != nil
	}
	if ready(nodes) {
		return nodes, nil
	}
	settled, waitErr := p.awaitSettings(ctx, d, ready)
	if waitErr != nil {
		return nil, fmt.Errorf("HARMONY_WLAN_ENTRY_NOT_FOUND: %w", waitErr)
	}
	return settled, nil
}

// Log fixed stage names and monotonic durations only. In particular, never
// include the Settings tree, the network name or text entered into fields.
func proxyStage(ctx context.Context, d contracts.Device, stage string) func() {
	started := time.Now()
	return func() {
		slog.InfoContext(ctx, "harmony proxy stage", "deviceId", d.DeviceID, "stage", stage, "durationMs", time.Since(started).Milliseconds())
	}
}

// openConnectedNetworkDetail reaches the connected network's detail page from
// wherever Settings currently is. The row and detail title must agree before
// the proxy sheet can be attributed to that currently connected network.
func (p *Provider) openConnectedNetworkDetail(ctx context.Context, d contracts.Device) (string, []wlanNode, error) {
	defer proxyStage(ctx, d, "navigate")()
	if err := p.verifyWLANPhone(ctx, d); err != nil {
		return "", nil, err
	}
	slog.InfoContext(ctx, "harmony proxy open detail: launching settings", "session", d.SessionID)
	if err := p.launchSettings(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy launchSettings failed", "error", err)
		return "", nil, err
	}
	slog.InfoContext(ctx, "harmony proxy settings launched")
	if err := sleepCtx(ctx, 1500); err != nil {
		return "", nil, err
	}
	nodes, err := p.settingsTreeForNavigation(ctx, d)
	if err != nil {
		return "", nil, err
	}
	var network string
	for step := 0; step < 6; step++ {
		switch settingsPage(nodes) {
		case "detail", "proxy":
			// Settings can reopen a detail for a network that is no longer
			// connected. Go back to the list and select the live connected row.
			if err := p.uiInputKeyBack(ctx, d); err != nil {
				return "", nil, err
			}
			if err := sleepCtx(ctx, 1000); err != nil {
				return "", nil, err
			}
		case "wlan_list":
			row := findConnectedWlanRow(nodes)
			if row == nil {
				// Saving a proxy can briefly drop the connected status while
				// WLAN reassociates. Wait for a connected row before opening
				// any detail, so the saved settings are read from live WLAN.
				nodes, err = p.awaitSettings(ctx, d, func(current []wlanNode) bool {
					if settingsPage(current) != "wlan_list" {
						return false
					}
					row = findConnectedWlanRow(current)
					return row != nil
				})
				if err != nil {
					return "", nil, fmt.Errorf("HARMONY_WLAN_CONNECTED_ROW_NOT_FOUND: %w", err)
				}
			}
			// Both physical devices and emulators can replace the list row ID
			// after Save. The connected SSID must match the detail title.
			network, _ = wlanRowStatus(nodes, row)
			if err := p.settingsTapNode(ctx, d, *row); err != nil {
				return "", nil, err
			}
			if err := sleepCtx(ctx, 1200); err != nil {
				return "", nil, err
			}
		default:
			// The home tree is admitted only when the WLAN entry is present.
			if err := p.settingsTapNode(ctx, d, *wlanEntryRow(nodes)); err != nil {
				return "", nil, err
			}
			if err := sleepCtx(ctx, 1200); err != nil {
				return "", nil, err
			}
		}
		nodes, err = p.settingsTreeForNavigation(ctx, d)
		if err != nil {
			return "", nil, err
		}
		if network != "" && settingsPage(nodes) == "detail" {
			if wlanDetailName(nodes) != network {
				return "", nil, errors.New("HARMONY_WLAN_NETWORK_IDENTITY_UNVERIFIED")
			}
			return network, nodes, nil
		}
	}
	return "", nil, errors.New("HARMONY_WLAN_DETAIL_NOT_REACHED")
}

// dismissOfflineWarning confirms the WLAN offline dialog when it is showing.
// Detection and button identity come from the platform dialog contract in
// providers.SystemDialogs — the same declaration the run-time dismissal
// consumes — so the proxy flow never drifts into its own private copy of what
// this dialog looks like. The dialog appears precisely because the freshly
// written capture proxy makes the system's connectivity probe fail, which is
// the steady state of capturing: "Yes" keeps the proxied network, never "No"
// (which would drop the network capture depends on). Returns true when a
// dialog was dismissed.
func (p *Provider) dismissOfflineWarning(ctx context.Context, d contracts.Device, nodes []wlanNode) (bool, error) {
	var dialog *providers.SystemDialog
	for i := range providers.SystemDialogs("harmony") {
		candidate := providers.SystemDialogs("harmony")[i]
		dialog = &candidate
		break
	}
	if dialog == nil {
		return false, nil
	}
	offline := false
	for _, n := range nodes {
		for _, marker := range dialog.Markers() {
			if strings.Contains(n.text, marker) {
				offline = true
				break
			}
		}
		if offline {
			break
		}
	}
	if !offline {
		return false, nil
	}
	for _, n := range nodes {
		matchedID := strings.HasSuffix(n.id, dialog.ButtonID) || n.id == dialog.ButtonID
		matchedText := false
		for _, caption := range dialog.ButtonCaptions() {
			if n.text == caption {
				matchedText = true
				break
			}
		}
		if n.class == "Button" && n.clickable && (matchedID || matchedText) {
			if err := p.settingsTapNode(ctx, d, n); err != nil {
				return false, err
			}
			slog.InfoContext(ctx, "harmony proxy offline warning confirmed: keeping proxied network")
			return true, nil
		}
	}
	return false, errors.New("HARMONY_OFFLINE_WARNING_NO_CONFIRM")
}

// revealProxyRow scrolls the network detail list until the clickable Proxy row
// is fully on screen. The detail list is short; the Proxy row sits below the
// fold and is revealed by upward swipes. Swipe geometry derives from the
// display size read off the tree root, never fixed device pixels.
func (p *Provider) revealProxyRow(ctx context.Context, d contracts.Device, nodes []wlanNode) (*wlanNode, error) {
	// The navigation already identified this detail page. A swipe invalidates
	// its coordinates, so only then read a fresh layout.
	network := wlanDetailName(nodes)
	for swipes := 0; ; swipes++ {
		if title := wlanDetailName(nodes); title != "" && title != network {
			return nil, errWLANProxyRestoreNetworkChanged
		}
		width, height := displayGeometry(nodes)
		if row := findClickableIDSuffix(nodes, proxyRowIDSuffix); row != nil && len(row.bounds) == 4 &&
			row.bounds[3] < height-120 && row.bounds[1] > 400 {
			return row, nil
		}
		if swipes == 5 {
			return nil, errors.New("HARMONY_PROXY_ROW_NOT_FOUND")
		}
		cx := width / 2
		if err := p.uiInputSwipe(ctx, d, cx, height*7/10, cx, height*9/20); err != nil {
			return nil, err
		}
		if err := sleepCtx(ctx, 800); err != nil {
			return nil, err
		}
		var err error
		nodes, err = p.settingsTreeClean(ctx, d)
		if err != nil {
			return nil, err
		}
	}
}

// displayGeometry reads the full-screen extent from the root node of the
// settings tree, falling back to the largest observed bounds. The proxy flow
// only ever uses it to scale swipe gestures to the current display.
func displayGeometry(nodes []wlanNode) (int64, int64) {
	var width, height int64
	for _, n := range nodes {
		if len(n.bounds) != 4 {
			continue
		}
		if n.class == "root" {
			return n.bounds[2] - n.bounds[0], n.bounds[3] - n.bounds[1]
		}
		if n.bounds[2] > width {
			width = n.bounds[2]
		}
		if n.bounds[3] > height {
			height = n.bounds[3]
		}
	}
	if width == 0 || height == 0 {
		return 1256, 2760
	}
	return width, height
}

func (p *Provider) openProxyPage(ctx context.Context, d contracts.Device, detail []wlanNode) ([]wlanNode, error) {
	defer proxyStage(ctx, d, "openEditor")()
	row, err := p.revealProxyRow(ctx, d, detail)
	if err != nil {
		return nil, err
	}
	if err := p.settingsTapNode(ctx, d, *row); err != nil {
		return nil, err
	}
	return p.awaitSettings(ctx, d, proxyEditorPresent)
}

// proxyEditorPresent is the terminal fact of opening the proxy sheet. The
// tree that satisfies it is the proxy editor itself, so it can be reused
// for the same page's state read without proving anything new through a
// second dump.
func proxyEditorPresent(nodes []wlanNode) bool {
	if len(proxyModeColumns(nodes, proxyModeManualTexts, proxyModeManualID)) == 0 ||
		len(proxyModeColumns(nodes, proxyModeNoneTexts, proxyModeNoneID)) == 0 {
		return false
	}
	// A sheet that restores its saved Manual selection reveals the input rows
	// after the mode columns render. The editor is only ready once its
	// declared state is fully rendered, so an already-Manual sheet counts
	// when both inputs exist, not when the mode column alone is visible.
	if proxyModeState(nodes, proxyModeManualTexts, proxyModeManualID) != nil {
		return findInput(nodes, hostnameInputID) != nil && findInput(nodes, portInputID) != nil
	}
	return true
}

// proxyModeState reads which mode column is currently selected. The selected
// column is the one whose checkbox/checkable state is on; the column node
// itself carries the checked flag on this build. The result is the matched
// column's node, or nil when neither mode is selected (the transient before
// the first selection settles).
func proxyModeState(nodes []wlanNode, candidates []string, idFragment string) *wlanNode {
	for _, n := range proxyModeColumns(nodes, candidates, idFragment) {
		if n.subtreeChecked {
			matched := n
			return &matched
		}
	}
	return nil
}

// switchProxyMode taps the target mode row and returns the live tree once it
// proves the selection settled. Selecting Manual reveals the host/port
// inputs asynchronously: the checked mode column is visible before the input
// rows render, and a system dialog dismissed in the same interval widens
// that window. Convergence therefore reads the real UI state — the selected
// mode column and, toward Manual, both input controls — instead of elapsed
// time. The tap is dispatched only against a freshly verified dialog-free
// tree, and it is dispatched once: when the selection never appears the scan
// budget fails the operation, because a tap that a dialog may have
// intercepted has an unknown effect and blindly tapping again is not a
// decision the UI state supports.
func (p *Provider) switchProxyMode(ctx context.Context, d contracts.Device, candidates []string, idFragment string, manual bool) ([]wlanNode, error) {
	// The snapshot the caller navigated on can predate a system dialog.
	// Re-read immediately before dispatching so settingsTreeClean answers
	// any covering dialog first and the tap targets the uncovered sheet.
	fresh, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return nil, err
	}
	tapped := false
	for _, n := range proxyModeColumns(fresh, candidates, idFragment) {
		if n.clickable {
			if err := p.settingsTapNode(ctx, d, n); err != nil {
				return nil, err
			}
			tapped = true
			break
		}
	}
	if !tapped {
		return nil, errors.New("HARMONY_PROXY_MODE_NOT_FOUND")
	}
	return p.awaitSettings(ctx, d, func(current []wlanNode) bool {
		if proxyModeState(current, candidates, idFragment) == nil {
			return false
		}
		if !manual {
			return true
		}
		return findInput(current, hostnameInputID) != nil && findInput(current, portInputID) != nil
	})
}

func (p *Provider) saveProxyPage(ctx context.Context, d contracts.Device, nodes []wlanNode, network string) (bool, error) {
	defer proxyStage(ctx, d, "save")()
	button := findClickableIDSuffix(nodes, saveButtonID)
	if button == nil {
		// OHOS 7 exposes the sheet save control as an accessibility-disabled
		// empty Button with only its nested caption carrying the localized
		// text, even when the control is visually enabled. The tap still has
		// to land inside that caption's containing bottom button; using the
		// caption bounds is semantic because the caption exists only inside
		// this save control on the proxy sheet.
		captionIndex := -1
		for i, n := range nodes {
			if textMatchesAny(n.text, proxySaveTexts) && len(n.bounds) == 4 {
				captionIndex = i
			}
		}
		if captionIndex >= 0 {
			button = &nodes[captionIndex]
		}
	}
	if button == nil {
		return false, errors.New("HARMONY_PROXY_SAVE_NOT_FOUND")
	}
	tapErr := p.settingsTapNode(ctx, d, *button)
	if tapErr != nil {
		var commandErr *providers.CommandError
		if !errors.As(tapErr, &commandErr) || commandErr.ExitCode < 0 && commandErr.Signal == nil {
			return false, fmt.Errorf("HARMONY_PROXY_SAVE_NOT_DISPATCHED: %w", tapErr)
		}
	}
	savedPage := func(nodes []wlanNode) bool {
		page := settingsPage(nodes)
		return page == "detail" || page == "wlan_list"
	}
	var err error
	if d.Kind == "physical" && providers.WirelessNetworkAddress(d.DebugTarget) {
		err = p.awaitWirelessSave(ctx, d, tapErr, savedPage)
	} else if tapErr == nil {
		_, err = p.awaitSettings(ctx, d, savedPage)
	} else {
		err = tapErr
	}
	if err != nil {
		return true, fmt.Errorf("HARMONY_PROXY_SAVE_UNCONFIRMED: %w", err)
	}
	// Save tears down and re-associates the WLAN. Returning as soon as the
	// proxy sheet disappears launches the app while DHCP and the proxy route
	// are still being applied. Wait for the same network to be reported
	// connected again, without reopening the proxy editor.
	if _, err := p.awaitSettings(ctx, d, func(current []wlanNode) bool {
		return wlanNetworkConnected(current, network)
	}); err != nil {
		return true, fmt.Errorf("HARMONY_PROXY_NETWORK_NOT_READY: %w", err)
	}
	return true, nil
}

// wlanNetworkConnected reports the settled post-Save WLAN state: the
// configured network is still the connected network. It intentionally reads
// only the network status, leaving the proxy value untouched so the operator
// never has to enter the same address a second time.
func wlanNetworkConnected(nodes []wlanNode, network string) bool {
	if network == "" {
		return false
	}
	switch settingsPage(nodes) {
	case "detail":
		if wlanDetailName(nodes) != network {
			return false
		}
		return wlanDetailConnected(nodes)
	case "wlan_list":
		row := findConnectedWlanRow(nodes)
		if row == nil {
			return false
		}
		name, _ := wlanRowStatus(nodes, row)
		return name == network
	}
	return false
}

// wlanDetailConnected proves the live connection state of an already
// identified detail page. When the tree exposes ap_state, that explicit
// status is authoritative and must report connected. Some builds omit
// ap_state; on those, the clickable disconnect action is the stable anchor
// that only a connected network's detail page exposes. The proxy row proves
// only that this is a detail page, not that its network is connected.
func wlanDetailConnected(nodes []wlanNode) bool {
	statusSeen := false
	connected := false
	for _, node := range nodes {
		if !strings.HasSuffix(node.id, ".ap_state.result") {
			continue
		}
		statusSeen = true
		if node.text == "" {
			continue
		}
		if !textMatchesAny(node.text, connectedDespTexts) {
			return false
		}
		connected = true
	}
	if statusSeen {
		return connected
	}
	return findClickableIDSuffix(nodes, disconnectRowIDSuffix) != nil
}

// fillProxyInputs drives the Manual inputs until the editor itself proves
// the requested values. Every scan is dialog-aware: the WLAN offline warning
// can surface at any point while the proxy leaves the network without
// connectivity, the keystrokes it covers never reach the inputs, and the
// sheet re-renders behind its dismissal, so the values already entered are
// only as trustworthy as the dialog-free tree that last observed them. State
// recovery after a dismissal is answering the dialog, re-reading the tree,
// and completing the inputs the new tree still shows wrong — the only
// condition under which a field is filled again. A value still wrong after a
// fill the same dialog-free generation observed means the loss has no dialog
// explanation, and repeating input would only mask whatever caused it, so
// the draft fails as HARMONY_PROXY_VALUE_MISMATCH. Only fields whose
// readback differs from the requested endpoint are touched, leaving other
// Manual settings alone.
func (p *Provider) fillProxyInputs(ctx context.Context, d contracts.Device, next wlanProxyState) error {
	defer proxyStage(ctx, d, "input")()
	deadline := time.Now().Add(settingsScanTimeout)
	filledAt := map[string]int{}
	generation := 0
	dismissals := 0
	var scanErr error
	for {
		nodes, err := p.settingsTree(ctx, d)
		if err != nil {
			scanErr = err
		} else {
			scanErr = nil
			dismissed, derr := p.dismissOfflineWarning(ctx, d, nodes)
			if derr != nil {
				return derr
			}
			if dismissed {
				dismissals++
				if dismissals > 4 {
					return errors.New("HARMONY_OFFLINE_WARNING_PERSISTENT")
				}
				generation++
			} else if host := findInput(nodes, hostnameInputID); host != nil {
				if port := findInput(nodes, portInputID); port != nil {
					if host.text == next.host && port.text == next.port {
						return nil
					}
					field, key, want := host, "host", next.host
					if host.text == next.host {
						field, key, want = port, "port", next.port
					}
					if filledGeneration, filled := filledAt[key]; filled && filledGeneration == generation {
						return errors.New("HARMONY_PROXY_VALUE_MISMATCH")
					}
					x, y := field.center()
					if err := p.fillField(ctx, d, x, y, want); err != nil {
						return err
					}
					filledAt[key] = generation
					if err := sleepCtx(ctx, 800); err != nil {
						return err
					}
					continue
				}
			}
		}
		if time.Now().After(deadline) {
			if scanErr != nil {
				return scanErr
			}
			return errors.New("HARMONY_PROXY_INPUTS_NOT_FOUND")
		}
		if err := sleepCtx(ctx, 700); err != nil {
			return err
		}
	}
}

type wlanProxyState struct {
	manual bool
	host   string
	port   string
}

type wlanProxyChange struct {
	network  string
	original wlanProxyState
	written  wlanProxyState
}

var (
	errWLANProxyRestoreNetworkChanged = errors.New("HARMONY_PROXY_RESTORE_NETWORK_CHANGED: the original WLAN is no longer connected, so its proxy could not be read back")
	errWLANProxyRestoreValueChanged   = errors.New("HARMONY_PROXY_RESTORE_VALUE_CHANGED")
)

func readWLANProxyState(nodes []wlanNode) (wlanProxyState, error) {
	manual := proxyModeState(nodes, proxyModeManualTexts, proxyModeManualID) != nil
	none := proxyModeState(nodes, proxyModeNoneTexts, proxyModeNoneID) != nil
	if manual == none {
		return wlanProxyState{}, errors.New("HARMONY_PROXY_MODE_UNVERIFIED")
	}
	if none {
		return wlanProxyState{}, nil
	}
	host := findInput(nodes, hostnameInputID)
	port := findInput(nodes, portInputID)
	if host == nil || port == nil || host.text == "" || port.text == "" {
		return wlanProxyState{}, errors.New("HARMONY_PROXY_INPUTS_NOT_FOUND")
	}
	return wlanProxyState{manual: true, host: host.text, port: port.text}, nil
}

func (p *Provider) openWLANProxyState(ctx context.Context, d contracts.Device, detail []wlanNode) (wlanProxyState, error) {
	nodes, err := p.openProxyPage(ctx, d, detail)
	if err != nil {
		return wlanProxyState{}, err
	}
	state, err := readWLANProxyState(nodes)
	if err != nil {
		return wlanProxyState{}, err
	}
	return state, nil
}

func (p *Provider) readProxyOnWLAN(ctx context.Context, d contracts.Device, expected string) (wlanProxyState, error) {
	_, state, err := p.readCurrentWLANProxy(ctx, d, expected)
	return state, err
}

func (p *Provider) readCurrentWLANProxy(ctx context.Context, d contracts.Device, expected string) (string, wlanProxyState, error) {
	network, nodes, err := p.openConnectedNetworkDetail(ctx, d)
	if err != nil {
		return "", wlanProxyState{}, fmt.Errorf("HARMONY_PROXY_NETWORK_UNVERIFIED: %w", err)
	}
	if expected != "" && network != expected {
		return network, wlanProxyState{}, errWLANProxyRestoreNetworkChanged
	}
	state, err := p.openWLANProxyState(ctx, d, nodes)
	if err != nil {
		return "", wlanProxyState{}, fmt.Errorf("HARMONY_PROXY_VALUE_UNVERIFIED: %w", err)
	}
	return network, state, nil
}

// proxyDraftReady is the terminal fact the pre-Save validation converges on:
// the proxy editor is open in the target mode, dialog-free, and a Manual
// draft has both inputs rendered. The sheet re-rendering behind a dismissed
// offline warning is a legal intermediate state of this page, so a single
// transient read can never conclude the draft failed — the validation waits
// for this declared state instead.
func proxyDraftReady(page []wlanNode, target wlanProxyState) bool {
	if target.manual {
		if proxyModeState(page, proxyModeManualTexts, proxyModeManualID) == nil {
			return false
		}
		return findInput(page, hostnameInputID) != nil && findInput(page, portInputID) != nil
	}
	return proxyModeState(page, proxyModeNoneTexts, proxyModeNoneID) != nil
}

// writeWLANProxy saves the validated draft once and confirms through
// saveProxyPage that Settings left the proxy editor. It flags errors for which
// Save could have reached Settings.
func (p *Provider) writeWLANProxy(ctx context.Context, d contracts.Device, network string, current, next wlanProxyState, beforeSave func() error) (bool, error) {
	if current.manual != next.manual {
		texts, id := proxyModeNoneTexts, proxyModeNoneID
		if next.manual {
			texts, id = proxyModeManualTexts, proxyModeManualID
		}
		if _, err := p.switchProxyMode(ctx, d, texts, id, next.manual); err != nil {
			return false, err
		}
	}
	if next.manual {
		if err := p.fillProxyInputs(ctx, d, next); err != nil {
			return false, err
		}
	}
	nodes, err := p.awaitSettings(ctx, d, func(page []wlanNode) bool {
		return proxyDraftReady(page, next)
	})
	if err != nil {
		return false, err
	}
	draft, err := readWLANProxyState(nodes)
	if err != nil {
		return false, err
	}
	if draft != next {
		return false, errors.New("HARMONY_PROXY_VALUE_MISMATCH")
	}
	if beforeSave != nil {
		if err := beforeSave(); err != nil {
			return false, err
		}
	}
	dispatched, err := p.saveProxyPage(ctx, d, nodes, network)
	if err != nil {
		return dispatched, err
	}
	return false, nil
}

func (p *Provider) applyWLANProxy(ctx context.Context, d contracts.Device, host string, port int) error {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wlanProxyTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	defer p.leaveSettings(ctx, d)
	slog.InfoContext(ctx, "harmony proxy apply start", "deviceId", d.DeviceID, "host", host, "port", port)
	network, current, err := p.readCurrentWLANProxy(ctx, d, "")
	if err != nil {
		return err
	}
	previous, pending, stateErr := p.pendingWLANProxy(d, network)
	if stateErr != nil {
		return stateErr
	}
	next := wlanProxyState{manual: true, host: host, port: strconv.Itoa(port)}
	if pending {
		if current != previous.written {
			if err := p.forgetWLANProxy(d, previous); err != nil {
				return err
			}
		} else if current != next {
			return errors.New("HARMONY_PROXY_RESTORE_PENDING: the previous capture proxy is still configured on this WLAN")
		}
	}
	if current == next {
		slog.InfoContext(ctx, "harmony proxy already matches", "deviceId", d.DeviceID)
		return nil
	}
	change := wlanProxyChange{network: network, original: current, written: next}
	var beforeSave func() error
	if d.Kind == "physical" {
		// The Settings UI cannot prove whether an interrupted Save reached the
		// device. Record ownership only after the validated draft is complete
		// and immediately before the first Save reaches Settings.
		beforeSave = func() error { return p.rememberWLANProxy(d, change) }
	}
	unconfirmed, err := p.writeWLANProxy(ctx, d, network, current, next, beforeSave)
	if d.Kind != "physical" && (err == nil || unconfirmed) {
		if err := p.rememberWLANProxy(d, change); err != nil {
			return err
		}
	}
	if unconfirmed {
		// Capture has not recorded DeviceSet yet. Settle the possible write
		// here while the listener is still available, including on cancellation.
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wlanProxyTimeout)
		defer cancel()
		return errors.Join(err, p.restoreWLANProxy(restoreCtx, d, change))
	}
	if err == nil {
		slog.InfoContext(ctx, "harmony proxy saved", "deviceId", d.DeviceID, "host", host, "port", port)
	}
	return err
}

// VerifyCaptureProxyAdoption reads the system default-network HTTP proxy fact
// through connection.getDefaultHttpProxy on the prepared session and requires
// it to match the capture address. Saving the WLAN proxy in Settings does not
// imply this fact: the default-network switch can settle after Save, and
// requests issued in that window bypass capture. A match on the first read
// passes immediately. Otherwise the wait keeps answering the WLAN offline
// warning while re-reading until the fact converges, without reopening the
// proxy editor or re-entering the address.
func (p *Provider) VerifyCaptureProxyAdoption(ctx context.Context, d contracts.Device, address string) error {
	if d.Platform != "harmony" {
		return nil
	}
	host, port, err := proxyAddress(address)
	if err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, settingsScanTimeout)
	defer cancel()
	readSucceeded := false
	for {
		current, readErr := p.Registry.DefaultHTTPProxy(waitCtx, d)
		if readErr == nil {
			readSucceeded = true
		}
		if readErr == nil && current.Host == host && current.Port == int64(port) {
			return nil
		}
		if waitCtx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if readSucceeded {
				return fmt.Errorf("HARMONY_PROXY_NOT_ADOPTED: capture proxy %s was saved in WLAN settings, but the system default network proxy did not match it within %s; inspect the device WLAN state before starting capture again", address, settingsScanTimeout)
			}
			return fmt.Errorf("HARMONY_PROXY_ADOPTION_UNVERIFIED: capture proxy %s default-network proxy read did not succeed within %s: %w", address, settingsScanTimeout, readErr)
		}
		if readErr != nil {
			return fmt.Errorf("HARMONY_PROXY_ADOPTION_UNVERIFIED: capture proxy %s default-network read failed: %w", address, readErr)
		}
		// A proxied network that fails the connectivity probe raises the
		// offline warning after Save; leaving it unanswered can stall default
		// network adoption. Answering is best-effort here: the proxy fact
		// above remains the convergence gate.
		if _, err := p.AnswerDeclaredSystemDialogs(waitCtx, d, time.Now()); err != nil && waitCtx.Err() == nil {
			slog.WarnContext(ctx, "harmony proxy adoption offline-warning answer failed", "deviceId", d.DeviceID, "error", err)
		}
		if err := sleepCtx(waitCtx, 400); err != nil && ctx.Err() != nil {
			return err
		}
	}
}

func (p *Provider) restoreWLANProxy(ctx context.Context, d contracts.Device, change wlanProxyChange) error {
	_, current, err := p.readCurrentWLANProxy(ctx, d, change.network)
	if err != nil {
		return err
	}
	return p.restoreObservedWLANProxy(ctx, d, change, current)
}

func (p *Provider) restoreObservedWLANProxy(ctx context.Context, d contracts.Device, change wlanProxyChange, current wlanProxyState) (result error) {
	defer func() {
		if result == nil {
			result = p.forgetWLANProxy(d, change)
			return
		}
		if errors.Is(result, errWLANProxyRestoreValueChanged) {
			// The caller treats a user-changed value as consumed ownership. A
			// failed consume must surface on its own: joining it with the
			// value-changed sentinel would let that caller swallow the delete
			// failure together with the sentinel.
			if deleteErr := p.forgetWLANProxy(d, change); deleteErr != nil {
				result = deleteErr
			}
		}
	}()
	if current == change.original {
		return nil
	}
	if current != change.written {
		slog.InfoContext(ctx, "harmony proxy changed since capture start", "deviceId", d.DeviceID)
		return errWLANProxyRestoreValueChanged
	}
	if unconfirmed, err := p.writeWLANProxy(ctx, d, change.network, current, change.original, nil); err != nil {
		if !unconfirmed {
			return fmt.Errorf("HARMONY_PROXY_RESTORE_FAILED: %w", err)
		}
		// An interrupted restore may already have committed. Verify the
		// original value once after cancellation without sending another Save.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settingsScanTimeout)
		defer cancel()
		saved, readErr := p.readProxyOnWLAN(readCtx, d, change.network)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		if saved == change.written {
			return fmt.Errorf("HARMONY_PROXY_RESTORE_NOT_APPLIED: %w", err)
		}
		if saved != change.original {
			return errWLANProxyRestoreValueChanged
		}
	}
	slog.InfoContext(ctx, "harmony proxy restored", "deviceId", d.DeviceID, "manual", change.original.manual)
	return nil
}
