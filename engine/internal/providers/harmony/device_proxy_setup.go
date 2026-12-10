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
	settingsAppID       = "com.huawei.hmos.settings"
	proxyRowIDSuffix    = "wifi_setup_proxy_entry"
	hostnameInputID     = "wifi_proxy_hostname"
	portInputID         = "wifi_proxy_port"
	saveButtonID        = "key_save_button"
	proxyModeManualID   = "key_proxy_option_manual"
	proxyModeNoneID     = "key_proxy_option_none"
	wifiEntryID         = "wifi_entry.title"
	availableWlanIDPart = "AvailableWlan"
	wlanRowSSIDIDSuffix = ".title"
	wlanRowDespIDSuffix = ".desp"
	settingsScanTimeout = 30 * time.Second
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
	// The foreground watcher and proxy navigation can read the tree at the
	// same time. A fixed remote path lets one dump truncate the file while the
	// other reader cats it, which produced intermittent HARMONY_SETTINGS_TREE_INVALID
	// unexpected-end errors in capture runs; each read therefore uses its own
	// file and removes only that file.
	remote := fmt.Sprintf("/data/local/tmp/vilox-settings-tree-%d.json", time.Now().UnixNano())
	if _, err := p.shell(ctx, d, []string{"uitest", "dumpLayout", "-p", remote}); err != nil {
		return nil, err
	}
	raw, err := p.shell(ctx, d, []string{"sh", "-c", "cat " + word(remote) + "; rm -f " + word(remote)})
	if err != nil {
		return nil, err
	}
	// OHOS 7 writes a human-facing "DumpLayout saved to:" status line before
	// the JSON document on the same shell stream. That prefix is command
	// status output, not document content; the document itself still has to be
	// complete and valid JSON below.
	if index := strings.Index(string(raw), "{\"attributes\""); index > 0 {
		raw = raw[index:]
	}
	var root hdcLayoutNode
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("HARMONY_SETTINGS_TREE_INVALID: %w", err)
	}
	return flattenHdcTree(root), nil
}

// settingsTreeClean reads the settings tree with the "no Internet access"
// offline warning already dismissed. The system raises that modal the moment
// the freshly written capture proxy makes its connectivity probe fail — which
// is the steady state of capturing, not an error — and the modal is a
// full-screen dialog that hides every control the flow navigates on. It can
// appear at any point: after the fill that first enables the proxy, after a
// clear-then-set cycle re-enables it, or on entry into an already-proxied
// detail page. Every reader therefore goes through this wrapper so the dialog
// is confirmed ("Yes" keeps the proxied network, exactly what capture wants)
// before the page is interpreted, no matter when it surfaces.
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

// leaveSettings returns the device to its home screen once the proxy flow has
// committed. The Settings application is the OS-owned configuration surface
// this flow drives, never the operator's destination: leaving it in the
// foreground would hide whatever the user (or a run about to launch its App)
// expects to interact with. Home is the neutral rest state — a run launches
// its own App forward from there, and a manual capture leaves the device on a
// screen the user recognises rather than a foreign settings page.
func (p *Provider) leaveSettings(ctx context.Context, d contracts.Device) {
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

// AnswerDeclaredSystemDialogs reads the foreground through the shell UiTest
// channel and answers every declared system dialog currently showing. The
// shell path is independent of the executor lane, so it can run while a
// native act is in flight without queuing behind the session's active slot —
// exactly the situation the run-time watcher exists for. Detection and
// button identity come from the same providers.SystemDialogs contract the
// orchestrator's own observation-time dismissal consumes, so neither side
// can drift into a private copy of what these dialogs look like. The flow
// returns true when at least one dialog was confirmed.
func (p *Provider) AnswerDeclaredSystemDialogs(ctx context.Context, d contracts.Device) (bool, error) {
	nodes, err := p.settingsTree(ctx, d)
	if err != nil {
		return false, err
	}
	answered := false
	for attempts := 0; attempts < 4; attempts++ {
		dismissed, derr := p.dismissOfflineWarning(ctx, d, nodes)
		if derr != nil {
			return answered, derr
		}
		if !dismissed {
			return answered, nil
		}
		answered = true
		nodes, err = p.settingsTree(ctx, d)
		if err != nil {
			return answered, err
		}
	}
	return answered, nil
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
	if findClickableIDSuffix(nodes, "ap_wifi_disconnect") != nil {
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
func wlanRowStatus(nodes []wlanNode, rowID string) (string, string) {
	var title, desp string
	for _, n := range nodes {
		if strings.HasSuffix(n.id, wlanRowSSIDIDSuffix) && strings.HasPrefix(n.id, rowID) {
			title = n.text
		}
		if strings.HasSuffix(n.id, wlanRowDespIDSuffix) && strings.HasPrefix(n.id, rowID) {
			desp = n.text
		}
	}
	return title, desp
}

// findConnectedWlanRow locates the connected network's clickable row in the
// WLAN list. The anchor is the row id's "AvailableWlan" segment, never the
// caption; the connected row is then the one whose ".desp" child reads the
// connected status in any supported locale. This avoids matching a network
// that is merely in range.
func findConnectedWlanRow(nodes []wlanNode) *wlanNode {
	for i := range nodes {
		if !nodes[i].clickable || !strings.Contains(nodes[i].id, availableWlanIDPart) {
			continue
		}
		if nodes[i].class != "Row" {
			continue
		}
		_, desp := wlanRowStatus(nodes, nodes[i].id)
		if textMatchesAny(desp, connectedDespTexts) {
			return &nodes[i]
		}
	}
	// Fallback for builds that collapse the child ids: the row's own combined
	// caption embeds the connected status (e.g. "bilibili-office-mobile,
	// 已连接"), which no saved-but-disconnected row ever carries.
	for i := range nodes {
		if !nodes[i].clickable || !strings.Contains(nodes[i].id, availableWlanIDPart) {
			continue
		}
		for _, candidate := range connectedDespTexts {
			if strings.Contains(nodes[i].text, candidate) {
				return &nodes[i]
			}
		}
	}
	return nil
}

// openConnectedNetworkDetail reaches the connected network's detail page from
// wherever Settings currently is. The WLAN list shows the connected network as
// a row carrying a "Connected" status; that row is the entry point.
func (p *Provider) openConnectedNetworkDetail(ctx context.Context, d contracts.Device) error {
	slog.InfoContext(ctx, "harmony proxy open detail: launching settings", "session", d.SessionID)
	if err := p.launchSettings(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy launchSettings failed", "error", err)
		return err
	}
	slog.InfoContext(ctx, "harmony proxy settings launched")
	if err := sleepCtx(ctx, 1500); err != nil {
		return err
	}
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return err
	}
	for step := 0; step < 6; step++ {
		switch settingsPage(nodes) {
		case "detail":
			return nil
		case "proxy":
			// Left on the proxy page from a previous run; back out to the detail.
			if err := p.uiInputKeyBack(ctx, d); err != nil {
				return err
			}
			if err := sleepCtx(ctx, 1000); err != nil {
				return err
			}
		case "wlan_list":
			row := findConnectedWlanRow(nodes)
			if row == nil {
				return errors.New("HARMONY_WLAN_CONNECTED_ROW_NOT_FOUND")
			}
			if err := p.settingsTapNode(ctx, d, *row); err != nil {
				return err
			}
			if err := sleepCtx(ctx, 1200); err != nil {
				return err
			}
		default:
			// Home or an unrelated page: open the WLAN list through its entry.
			// The clickable target is the "wifi_entry" row itself; its title
			// child ("wifi_entry.title") carries the caption but is not the
			// tap target.
			row := findClickableExactID(nodes, "wifi_entry")
			if row == nil {
				if title := findClickableIDSuffix(nodes, wifiEntryID); title != nil {
					row = title
				} else if labels := findByAnyText(nodes, wlanEntryTexts); len(labels) != 0 {
					label := labels[len(labels)-1]
					row = &label
				}
			}
			if row == nil {
				return errors.New("HARMONY_WLAN_ENTRY_NOT_FOUND")
			}
			if err := p.settingsTapNode(ctx, d, *row); err != nil {
				return err
			}
			if err := sleepCtx(ctx, 1200); err != nil {
				return err
			}
		}
		nodes, err = p.settingsTreeClean(ctx, d)
		if err != nil {
			return err
		}
		if settingsPage(nodes) == "detail" {
			return nil
		}
	}
	if settingsPage(nodes) == "detail" {
		return nil
	}
	return errors.New("HARMONY_WLAN_DETAIL_NOT_REACHED")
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
			return true, sleepCtx(ctx, 1200)
		}
	}
	return false, errors.New("HARMONY_OFFLINE_WARNING_NO_CONFIRM")
}

// revealProxyRow scrolls the network detail list until the clickable Proxy row
// is fully on screen. The detail list is short; the Proxy row sits below the
// fold and is revealed by upward swipes. Swipe geometry derives from the
// display size read off the tree root, never fixed device pixels.
func (p *Provider) revealProxyRow(ctx context.Context, d contracts.Device) (*wlanNode, error) {
	for attempt := 0; attempt < 5; attempt++ {
		nodes, err := p.settingsTreeClean(ctx, d)
		if err != nil {
			return nil, err
		}
		width, height := displayGeometry(nodes)
		if row := findClickableIDSuffix(nodes, proxyRowIDSuffix); row != nil && len(row.bounds) == 4 &&
			row.bounds[3] < height-120 && row.bounds[1] > 400 {
			return row, nil
		}
		cx := width / 2
		if err := p.uiInputSwipe(ctx, d, cx, height*7/10, cx, height*9/20); err != nil {
			return nil, err
		}
		if err := sleepCtx(ctx, 800); err != nil {
			return nil, err
		}
	}
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return nil, err
	}
	if row := findClickableIDSuffix(nodes, proxyRowIDSuffix); row != nil {
		return row, nil
	}
	return nil, errors.New("HARMONY_PROXY_ROW_NOT_FOUND")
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

func (p *Provider) openProxyPage(ctx context.Context, d contracts.Device) error {
	row, err := p.revealProxyRow(ctx, d)
	if err != nil {
		return err
	}
	if err := p.settingsTapNode(ctx, d, *row); err != nil {
		return err
	}
	_, err = p.awaitSettings(ctx, d, func(ns []wlanNode) bool {
		return len(proxyModeColumns(ns, proxyModeManualTexts, proxyModeManualID)) != 0 && len(proxyModeColumns(ns, proxyModeNoneTexts, proxyModeNoneID)) != 0
	})
	return err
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

// selectProxyMode taps the None or Manual mode row whose caption matches the
// candidate set. Tapping the column center selects the radio without the
// ambiguity of the duplicated label/summary texts. When the target mode is
// already selected the tap is a harmless no-op, so callers may select
// unconditionally; the readback that decides idempotence happens before this
// is ever reached.
func (p *Provider) selectProxyMode(ctx context.Context, d contracts.Device, candidates []string, idFragment string) error {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return err
	}
	for _, n := range proxyModeColumns(nodes, candidates, idFragment) {
		if n.clickable {
			if err := p.settingsTapNode(ctx, d, n); err != nil {
				return err
			}
			return sleepCtx(ctx, 1200)
		}
	}
	return errors.New("HARMONY_PROXY_MODE_NOT_FOUND")
}

func (p *Provider) saveProxyPage(ctx context.Context, d contracts.Device) error {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return err
	}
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
		return errors.New("HARMONY_PROXY_SAVE_NOT_FOUND")
	}
	if err := p.settingsTapNode(ctx, d, *button); err != nil {
		return err
	}
	return sleepCtx(ctx, 1500)
}

// fillProxyInputs enters host and port into the Manual inputs and saves. Each
// value is read back off the tree before committing so a field that did not
// take the overwrite can never be saved as a corrupt proxy.
func (p *Provider) fillProxyInputs(ctx context.Context, d contracts.Device, host string, port int) error {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return err
	}
	hostField := findInput(nodes, hostnameInputID)
	portField := findInput(nodes, portInputID)
	if hostField == nil || portField == nil {
		return errors.New("HARMONY_PROXY_INPUTS_NOT_FOUND")
	}
	x, y := hostField.center()
	if err := p.fillField(ctx, d, x, y, host); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 800); err != nil {
		return err
	}
	x, y = portField.center()
	if err := p.fillField(ctx, d, x, y, strconv.Itoa(port)); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 800); err != nil {
		return err
	}
	// Read back before committing: appending into a non-empty field must never
	// be saved as a corrupt proxy value.
	nodes, err = p.settingsTreeClean(ctx, d)
	if err != nil {
		return err
	}
	hostField = findInput(nodes, hostnameInputID)
	portField = findInput(nodes, portInputID)
	if hostField == nil || portField == nil {
		return errors.New("HARMONY_PROXY_INPUTS_LOST")
	}
	if hostField.text != host || portField.text != strconv.Itoa(port) {
		return fmt.Errorf("HARMONY_PROXY_VALUE_MISMATCH host %q port %q", hostField.text, portField.text)
	}
	return p.saveProxyPage(ctx, d)
}

// ApplyWLANProxy writes the capture proxy into the connected network's WLAN
// settings and saves the Manual configuration.
//
// The flow is idempotent on purpose: capture.start runs on every run, and the
// proxy it writes rarely changes across consecutive runs on one device.
// Because HarmonyOS exposes no shell read of the committed WLAN proxy, the
// current value can only be inspected inside the proxy page itself — so the
// navigation always happens, but once the page shows Manual already selected
// with exactly the target host and port, the flow leaves without re-filling
// or re-saving. That keeps a repeat capture from re-typing into focused
// fields and from committing an identical save that briefly drops the very
// connectivity the running capture depends on.
func (p *Provider) ApplyWLANProxy(ctx context.Context, d contracts.Device, host string, port int) error {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
	}
	slog.InfoContext(ctx, "harmony proxy apply start", "host", host, "port", port)
	if err := p.openConnectedNetworkDetail(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy detail failed", "error", err)
		return err
	}
	slog.InfoContext(ctx, "harmony proxy detail reached")
	if err := p.openProxyPage(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy open page failed", "error", err)
		return err
	}
	slog.InfoContext(ctx, "harmony proxy page reached")
	if p.proxyAlreadyApplied(ctx, d, host, port) {
		slog.InfoContext(ctx, "harmony proxy already applied; leaving without re-save", "host", host, "port", port)
		p.leaveSettings(ctx, d)
		return nil
	}
	if err := p.selectProxyMode(ctx, d, proxyModeManualTexts, proxyModeManualID); err != nil {
		slog.WarnContext(ctx, "harmony proxy select manual failed", "error", err)
		return err
	}
	slog.InfoContext(ctx, "harmony proxy manual selected")
	err2 := p.fillProxyInputs(ctx, d, host, port)
	if err2 != nil {
		slog.WarnContext(ctx, "harmony proxy fill failed", "error", err2)
	} else {
		slog.InfoContext(ctx, "harmony proxy fill saved")
		p.leaveSettings(ctx, d)
	}
	return err2
}

// proxyAlreadyApplied reports whether the proxy page currently shows Manual
// selected with exactly the target host and port. The inputs only render in
// Manual mode, so their presence with the right values plus the selected
// Manual column is conclusive; any deviation (None selected, a stale host, a
// truncated port) returns false and the fill proceeds. A read error also
// returns false — the fill path re-reads and surfaces its own error rather
// than letting a probe failure skip a needed write.
func (p *Provider) proxyAlreadyApplied(ctx context.Context, d contracts.Device, host string, port int) bool {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return false
	}
	manual := proxyModeState(nodes, proxyModeManualTexts, proxyModeManualID)
	hostField := findInput(nodes, hostnameInputID)
	portField := findInput(nodes, portInputID)
	applied := manual != nil && hostField != nil && portField != nil &&
		hostField.text == host && portField.text == strconv.Itoa(port)
	var hostText, portText string
	manualChecked := manual != nil
	if hostField != nil {
		hostText = hostField.text
	}
	if portField != nil {
		portText = portField.text
	}
	slog.InfoContext(ctx, "harmony proxy idempotence probe",
		"manualSelected", manualChecked, "host", hostText, "port", portText,
		"wantHost", host, "wantPort", port, "applied", applied)
	return applied
}

// ClearWLANProxy selects None on the connected network's proxy page and saves.
// It is idempotent in the same sense as ApplyWLANProxy: when the page already
// shows None selected there is nothing to undo, so the flow leaves without a
// redundant save.
func (p *Provider) ClearWLANProxy(ctx context.Context, d contracts.Device) error {
	slog.InfoContext(ctx, "harmony proxy clear start")
	if err := p.openConnectedNetworkDetail(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy clear detail failed", "error", err)
		return err
	}
	if err := p.openProxyPage(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy clear open page failed", "error", err)
		return err
	}
	if p.proxyAlreadyCleared(ctx, d) {
		slog.InfoContext(ctx, "harmony proxy already cleared; leaving without re-save")
		p.leaveSettings(ctx, d)
		return nil
	}
	if err := p.selectProxyMode(ctx, d, proxyModeNoneTexts, proxyModeNoneID); err != nil {
		slog.WarnContext(ctx, "harmony proxy clear select none failed", "error", err)
		return err
	}
	if err := p.saveProxyPage(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony proxy clear save failed", "error", err)
		return err
	}
	slog.InfoContext(ctx, "harmony proxy cleared")
	p.leaveSettings(ctx, d)
	return nil
}

// proxyAlreadyCleared reports whether the proxy page currently shows None
// selected. In None mode the host/port inputs are not rendered, so the
// selected None column alone is the terminal fact.
func (p *Provider) proxyAlreadyCleared(ctx context.Context, d contracts.Device) bool {
	nodes, err := p.settingsTreeClean(ctx, d)
	if err != nil {
		return false
	}
	return proxyModeState(nodes, proxyModeNoneTexts, proxyModeNoneID) != nil
}
