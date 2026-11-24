package harmony

import (
	"errors"
	"regexp"
	"strings"

	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

// AsyncInstallFinish forwards the BMS terminal result as msg: after its child
// completes. The host may exit zero for an installation refusal, so exit status
// alone does not distinguish failure from success. AppMod finish completes the
// HDC exchange; an incomplete or conflicting transcript remains unknown.
// https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/daemon/daemon_app.cpp#L147-L167
var installInfoPrefix = regexp.MustCompile(`^\[Info\]App install path:([^\x00-\x1f]+?)(?:, queuesize:0,)? msg:`)

// This BMS result explicitly refuses a lower version. Other codes, including
// BMS's own wait timeout and unknown service errors, do not prove effect closure.
// https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/tools/bm-tool.md#9568263-无法降级安装
const installDowngradeRefusal = "error: failed to install bundle. code:9568263 error: install version downgrade."

// BMS refuses this update when the installed and proposed signatures differ.
// https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/tools/bm-tool.md#9568332-签名不一致导致安装失败
const installSignatureRefusal = "error: failed to install bundle. code:9568332 error: install sign info inconsistent."

// BMS rejects a package whose signature does not identify its bundle.
// https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/tools/bm-tool.md#9568329-签名信息验证失败
const installInvalidSignatureRefusal = "error: failed to install bundle. code:9568329 error: verify signature failed."

// BMS rejects an unsigned package before it can affect the installed app.
// The complete AppMod transcript is still a terminal installation failure,
// so retaining it as unknown would unnecessarily fence the device.
const installNoSignatureRefusal = "error: failed to install bundle. code:9568320 error: no signature file."

// BMS rejects the installation when it cannot reserve disk space for the HAP.
const installDiskSpaceRefusal = "error: failed to install bundle. code:9568288 error: install failed due to insufficient disk memory."

// Keep the original bounded command capture when preparation cannot complete.
// Bytes stay lossless across JSON persistence; diagnostics do not establish an
// installation outcome or authorize closing its resource.
func installDiagnostics(stepID string, stdout []byte, err error) map[string]any {
	capture := map[string]any{
		"stepId": stepID, "stdout": append([]byte{}, stdout...),
		"stderr": []byte{}, "exitCode": 0, "outputComplete": true,
	}
	if err != nil {
		capture["commandError"], capture["outputComplete"] = err.Error(), false
		var command *providers.CommandError
		if errors.As(err, &command) {
			capture["stdout"] = append([]byte{}, command.Stdout...)
			capture["stderr"] = append([]byte{}, command.Stderr...)
			capture["exitCode"], capture["outputComplete"] = command.ExitCode, command.OutputComplete
			if command.ContextErr != nil {
				capture["contextError"] = command.ContextErr.Error()
			}
			if command.Signal != nil {
				capture["signal"] = command.Signal.String()
			}
		}
	}
	return map[string]any{"harmonyInstallDiagnostics": capture}
}

func installMessage(output []byte, artifact string) (string, bool, bool) {
	text := strings.ReplaceAll(string(output), "\r\n", "\n")
	if strings.ContainsAny(text, "\r\x00") {
		return "", false, false
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	completed := len(lines) == 2 && lines[1] == "AppMod finish" && strings.HasSuffix(text, "\n")
	if len(lines) != 1 && !completed {
		return "", false, false
	}
	message := lines[0]
	if strings.HasPrefix(message, "msg:") {
		message = strings.TrimPrefix(message, "msg:")
	} else {
		prefix := installInfoPrefix.FindStringSubmatch(message)
		if prefix == nil || artifact != "" && prefix[1] != artifact {
			return "", false, false
		}
		message = strings.TrimPrefix(message, prefix[0])
	}
	message = strings.TrimRight(message, " \t")
	if strings.HasSuffix(message, "]") {
		message = strings.TrimRight(strings.TrimSuffix(message, "]"), " \t")
	}
	return message, completed, true
}

func installFailure(stdout, stderr []byte, app, artifact string) *providers.AppTerminalError {
	if len(stderr) != 0 {
		return nil
	}
	message, completed, ok := installMessage(stdout, artifact)
	if !ok || !completed {
		return nil
	}
	var code string
	errorCode := "HARMONY_INSTALL_FAILED"
	switch message {
	case installDowngradeRefusal:
		code = "9568263"
	case installSignatureRefusal:
		code = "9568332"
	case installInvalidSignatureRefusal:
		code = "9568329"
	case installNoSignatureRefusal:
		code = "9568320"
	case installDiskSpaceRefusal:
		code = "9568288"
		errorCode = "HARMONY_INSTALL_INSUFFICIENT_DISK_SPACE"
	default:
		return nil
	}
	return &providers.AppTerminalError{Code: errorCode, Proof: "hdc-install-failed:" + app + ":bms:" + code + ":" + digest.Hash(stdout), Stdout: append([]byte(nil), stdout...), Stderr: append([]byte(nil), stderr...)}
}

func installResult(output []byte, err error, app, artifact string) error {
	var stderr []byte
	if err != nil {
		var failure *providers.CommandError
		if !errors.As(err, &failure) || failure.ContextErr != nil || failure.Signal != nil || failure.ExitCode <= 0 || !failure.OutputComplete {
			return errors.New("HARMONY_INSTALL_RECEIPT_UNCONFIRMED")
		}
		output, stderr = failure.Stdout, failure.Stderr
	}
	if failure := installFailure(output, stderr, app, artifact); failure != nil {
		return failure
	}
	if err != nil || !installComplete(output) {
		return errors.New("HARMONY_INSTALL_RECEIPT_UNCONFIRMED")
	}
	return nil
}
