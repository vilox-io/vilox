package runtimecontrol

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// Both launchd jobs need the same platform SDK roots and device server ports.
var launchdToolEnv = []string{"ANDROID_HOME", "ANDROID_SDK_ROOT", "JAVA_HOME", "OHOS_BASE_SDK_HOME", "HDC_HOME", "DEVECO_SDK_HOME", "HDC_SERVER_PORT", "OHOS_HDC_SERVER_PORT"}

// A dynamically loaded, one-shot user job survives its CLI/MCP/App launcher.
// It has no login registration, demand sockets or KeepAlive restart policy.
// Its stable label also prevents a second launch while readiness is uncertain.
func startManaged(ctx context.Context, label, root, binary string, args []string) error {
	file, err := os.CreateTemp(root, ".engine-*.plist")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.Write(launchdDefinition(label, root, binary, args)); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	command := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), file.Name())
	if err = command.Run(); err != nil {
		return fmt.Errorf("RUNTIME_SERVICE_START_FAILED: %w", err)
	}
	return nil
}

func launchdDefinition(label, root, binary string, args []string) []byte {
	var out bytes.Buffer
	out.WriteString(xml.Header + `<plist version="1.0"><dict>`)
	value := func(tag, text string) {
		out.WriteString("<" + tag + ">")
		_ = xml.EscapeText(&out, []byte(text))
		out.WriteString("</" + tag + ">")
	}
	for _, pair := range [][2]string{{"Label", label}, {"WorkingDirectory", root}, {"StandardOutPath", filepath.Join(root, "engine.log")}, {"StandardErrorPath", filepath.Join(root, "engine.log")}, {"ProcessType", "Interactive"}} {
		value("key", pair[0])
		value("string", pair[1])
	}
	// Declare the responsible app for macOS local network privacy because this
	// independent user agent is not installed using SMAppService.
	value("key", "AssociatedBundleIdentifiers")
	value("string", "dev.vilox.studio")
	out.WriteString(`<key>ProgramArguments</key><array>`)
	for _, arg := range append([]string{binary}, args...) {
		value("string", arg)
	}
	out.WriteString(`</array><key>RunAtLoad</key><true/><key>KeepAlive</key><false/><key>LaunchOnlyOnce</key><true/><key>Umask</key><integer>63</integer>`)
	// Preserve tool discovery and explicit execution diagnostics; launchd
	// supplies the user session. Diagnostics do not widen domain access.
	out.WriteString(`<key>EnvironmentVariables</key><dict>`)
	for _, name := range append([]string{"PATH", "VILOX_EXECUTION_TIMINGS"}, launchdToolEnv...) {
		if text, exists := os.LookupEnv(name); exists {
			value("key", name)
			value("string", text)
		}
	}
	out.WriteString(`</dict></dict></plist>`)
	return out.Bytes()
}
