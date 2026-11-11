package harmony

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type harmonyWebViewAdapter struct{ provider *Provider }

func (p *Provider) WebViewAdapter() webview.Adapter { return &harmonyWebViewAdapter{provider: p} }

func webViewUniqueObject(raw []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("HARMONY_WEBVIEW_BUNDLE_OBJECT_INVALID")
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil, errors.New("HARMONY_WEBVIEW_BUNDLE_OBJECT_AMBIGUOUS")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields[name] = value
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("HARMONY_WEBVIEW_BUNDLE_OBJECT_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("HARMONY_WEBVIEW_BUNDLE_TRAILING_DATA")
	}
	return fields, nil
}

// ApplicationInfo's name is the bundleName and uid is its OS-assigned user
// identity. This is an OS mapping, not a package substring or socket label.
// https://github.com/openharmony/bundlemanager_bundle_framework/blob/master/interfaces/inner_api/appexecfwk_base/include/application_info.h
func harmonyBundleUID(raw []byte, app string) (string, error) {
	text := strings.TrimSpace(string(raw))
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return "", errors.New("HARMONY_WEBVIEW_BUNDLE_UID_UNCONFIRMED")
	}
	prefix := strings.TrimSpace(text[:start])
	if prefix != "" && prefix != app+":" {
		return "", errors.New("HARMONY_WEBVIEW_BUNDLE_UID_UNCONFIRMED")
	}
	root, err := webViewUniqueObject([]byte(text[start:]))
	if err != nil {
		return "", err
	}
	info := root["applicationInfo"]
	if _, err := webViewUniqueObject(info); err != nil {
		return "", err
	}
	var document struct {
		Name       string `json:"name"`
		BundleName string `json:"bundleName"`
		UID        *int64 `json:"uid"`
	}
	if contracts.DecodeJSON(info, &document) != nil || document.Name != app || document.BundleName != "" && document.BundleName != app || document.UID == nil || *document.UID <= 0 {
		return "", errors.New("HARMONY_WEBVIEW_BUNDLE_UID_UNCONFIRMED")
	}
	return strconv.FormatInt(*document.UID, 10), nil
}

func (a *harmonyWebViewAdapter) owner(ctx context.Context, d contracts.Device, app string, port int) (webview.Owner, error) {
	defer executiontrace.Stage(ctx, "webview.owner")()
	if err := a.provider.verifyDeviceIdentity(ctx, d); err != nil {
		return webview.Owner{}, err
	}
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil || foreground != app {
		return webview.Owner{}, errors.New("HARMONY_WEBVIEW_FOREGROUND_UNCONFIRMED")
	}
	raw, err := a.provider.shell(ctx, d, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil {
		return webview.Owner{}, err
	}
	processes, err := webview.ProcessTable(raw, app)
	if err != nil {
		return webview.Owner{}, err
	}
	var main webview.LinuxProcess
	for _, process := range processes {
		if process.Name == app {
			main = process
		}
	}
	// The PID comes from the selected App's process inventory. Read the related
	// kernel and BundleManager facts in one HDC stream; each command must finish
	// successfully before the next text record. HDC shell drops NUL bytes, so
	// use the ASCII record separator instead. The hardware checks still enclose
	// the entire read, and no owner fact is cached between DOM operations.
	commands := [][]string{
		{"cat", "/proc/" + main.PID + "/status"},
		{"bm", "dump", "-n", app},
		{"cat", "/proc/" + main.PID + "/stat"},
		{"cat", "/proc/net/tcp", "/proc/net/tcp6"},
		{"bm", "get", "--udid"},
	}
	var script strings.Builder
	script.WriteString("set -e\n")
	for index, command := range commands {
		if index > 0 {
			script.WriteString("printf '\\036'\n")
		}
		for index, argument := range command {
			if index > 0 {
				script.WriteByte(' ')
			}
			script.WriteString(word(argument))
		}
		script.WriteByte('\n')
	}
	read := executiontrace.Stage(ctx, "webview.owner.process")
	raw, err = a.provider.shell(ctx, d, []string{"sh", "-c", script.String()})
	read()
	if err != nil {
		return webview.Owner{}, err
	}
	facts := bytes.Split(raw, []byte{0x1e})
	if len(facts) != len(commands) {
		return webview.Owner{}, errors.New("HARMONY_WEBVIEW_PROCESS_SNAPSHOT_INVALID")
	}
	uid, err := webview.ProcessUID(facts[0])
	if err != nil {
		return webview.Owner{}, err
	}
	bundleUID, err := harmonyBundleUID(facts[1], app)
	if err != nil || bundleUID != uid {
		return webview.Owner{}, errors.New("HARMONY_WEBVIEW_PROCESS_BUNDLE_UID_DIFFERS")
	}
	start, err := webview.ProcessStart(facts[2], main.PID)
	if err != nil {
		return webview.Owner{}, err
	}
	inode, err := webview.TCPListener(facts[3], port, uid)
	if err != nil {
		return webview.Owner{}, err
	}
	// This is the final command in the same selected HDC stream, after every
	// process/socket fact. Keep the enclosing hardware read without a separate
	// client process and round trip; no hardware or owner fact is cached.
	observed, err := hardwareIdentityFromOutput(facts[4])
	if err != nil {
		return webview.Owner{}, err
	}
	if "harmony:"+observed != d.PlatformIdentityRef {
		return webview.Owner{}, errors.New("HARMONY_DEBUG_CARRIER_IDENTITY_CHANGED")
	}
	return webview.Owner{App: app, ProcessID: main.PID, ProcessStart: start, Proof: webview.Proof(map[string]any{"hardware": d.PlatformIdentityRef, "mainPID": main.PID, "mainStart": start, "bundleUID": bundleUID, "kernelUID": uid, "inode": inode, "port": port})}, nil
}

func harmonyForwardPresent(raw []byte, target, local, remote string) (bool, error) {
	if len(raw) >= 4<<20 {
		return false, errors.New("HARMONY_WEBVIEW_FORWARD_INVENTORY_INCOMPLETE")
	}
	text := strings.TrimSpace(string(raw))
	if text == "[Empty]" {
		return false, nil
	}
	if text == "" {
		return false, errors.New("HARMONY_WEBVIEW_FORWARD_INVENTORY_INVALID")
	}
	found := false
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 || (fields[3] != "[Forward]" && fields[3] != "[Reverse]") {
			return false, errors.New("HARMONY_WEBVIEW_FORWARD_INVENTORY_INVALID")
		}
		if fields[3] == "[Forward]" && fields[1] == local {
			if found || fields[0] != target || fields[2] != remote {
				return false, errors.New("HARMONY_WEBVIEW_FORWARD_OWNER_CHANGED")
			}
			found = true
		}
	}
	return found, nil
}

func (a *harmonyWebViewAdapter) ConfirmForwardAbsent(ctx context.Context, metadata map[string]any) (string, error) {
	target, _ := metadata["debugTarget"].(string)
	local, _ := metadata["local"].(string)
	remote, _ := metadata["remote"].(string)
	if target == "" || local == "" || remote == "" {
		return "", errors.New("HARMONY_WEBVIEW_FORWARD_BINDING_REQUIRED")
	}
	// These listeners belong to the host HDC server. The complete inventory
	// can prove the original route absent after its device connection is lost;
	// it grants no authority to remove a route or control a replacement App.
	raw, err := providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"-t", target, "fport", "ls"}, Timeout: 3 * time.Second})
	if err != nil {
		return "", err
	}
	present, err := harmonyForwardPresent(raw, target, local, remote)
	if err != nil {
		return "", err
	}
	if present {
		return "", errors.New("HARMONY_WEBVIEW_FORWARD_CLOSURE_UNCONFIRMED")
	}
	return "owned-hdc-forward-absent:" + target + ":" + local + ":" + remote, nil
}

func (a *harmonyWebViewAdapter) Open(ctx context.Context, d contracts.Device, app string, options webview.Options, resources webview.Resources) (webview.Browser, error) {
	if !webview.ValidApp(app) || options.DebugPort < 1025 || options.DebugPort > 65535 || resources == nil {
		return nil, errors.New("HARMONY_EXPLICIT_APP_DEBUG_PORT_REQUIRED")
	}
	before, err := a.owner(ctx, d, app, options.DebugPort)
	if err != nil {
		return nil, err
	}
	port, err := providers.FreePort()
	if err != nil {
		return nil, err
	}
	local, remote := "tcp:"+strconv.Itoa(port), "tcp:"+strconv.Itoa(options.DebugPort)
	command := func(callCtx context.Context, args ...string) ([]byte, error) {
		if err := a.provider.verifyDeviceIdentity(callCtx, d); err != nil {
			return nil, err
		}
		return providers.Run(callCtx, providers.Command{Tool: a.provider.Tool, Args: append([]string{"-t", d.DebugTarget}, args...), Timeout: 3 * time.Second})
	}
	raw, err := command(ctx, "fport", "ls")
	if err != nil {
		return nil, err
	}
	present, err := harmonyForwardPresent(raw, d.DebugTarget, local, remote)
	if err != nil || present {
		return nil, errors.New("HARMONY_WEBVIEW_FORWARD_PORT_ALREADY_OWNED")
	}
	resource, err := resources.Prepare(ctx, "forward", map[string]any{"platform": "harmony", "debugTarget": d.DebugTarget, "local": local, "remote": remote, "processProof": before.Proof})
	if err != nil {
		return nil, err
	}
	closeRoute := func(closeCtx context.Context) error {
		raw, err := command(closeCtx, "fport", "ls")
		if err != nil {
			return err
		}
		present, err := harmonyForwardPresent(raw, d.DebugTarget, local, remote)
		if err != nil {
			return err
		}
		if present {
			if _, err := command(closeCtx, "fport", "rm", local, remote); err != nil {
				return err
			}
		}
		raw, err = command(closeCtx, "fport", "ls")
		if err != nil {
			return err
		}
		present, err = harmonyForwardPresent(raw, d.DebugTarget, local, remote)
		if err != nil || present {
			return errors.New("HARMONY_WEBVIEW_FORWARD_CLOSURE_UNCONFIRMED")
		}
		return resources.Closed(closeCtx, resource, "owned-hdc-forward-absent:"+d.DebugTarget+":"+local+":"+remote)
	}
	if _, err := command(ctx, "fport", local, remote); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = closeRoute(closeCtx)
		cancel()
		return nil, errors.New("HARMONY_WEBVIEW_FORWARD_CREATION_UNCONFIRMED")
	}
	raw, err = command(ctx, "fport", "ls")
	present, verifyErr := harmonyForwardPresent(raw, d.DebugTarget, local, remote)
	if err != nil || verifyErr != nil || !present {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = closeRoute(closeCtx)
		cancel()
		return nil, errors.New("HARMONY_WEBVIEW_FORWARD_CREATION_UNCONFIRMED")
	}
	return webview.NewCDPBrowser(fmt.Sprintf("http://127.0.0.1:%d", port), app, func(verifyCtx context.Context) (webview.Owner, error) {
		owner, err := a.owner(verifyCtx, d, app, options.DebugPort)
		if err == nil && owner != before {
			return webview.Owner{}, errors.New("HARMONY_WEBVIEW_APP_OR_SOCKET_CHANGED")
		}
		return owner, err
	}, closeRoute)
}
