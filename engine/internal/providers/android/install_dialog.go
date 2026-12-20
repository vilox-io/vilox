package android

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

const androidInstallVersionDowngradeMarker = "INSTALL_FAILED_VERSION_DOWNGRADE"
const androidInstallVersionDowngradeCode = "ANDROID_INSTALL_VERSION_DOWNGRADE"

// Vendor package installers gate adb installation behind a manual risk or
// account confirmation. On vivo/oppo/xiaomi/huawei the confirmation surfaces
// as a packageinstaller activity whose only action is a bottom confirmation
// button. Unattended, the install blocks forever and every dependent command
// deadline-fails.
//
// The confirmation page itself defeats uiautomator: it holds the screen and
// the accessibility service, so `uiautomator dump` is killed exactly when it
// would be needed to read the button bounds. The answering path here therefore
// never reads the view tree. It observes the focused window through `dumpsys
// window` (which keeps working) and answers with an estimated tap in the bottom
// button band, because the AOSP package-installer layout pins the affirmative
// action to the bottom-centre of the screen on every vendor skin.
//
// The watcher runs only for the duration of one install Vilox itself issued;
// it is not a background service and never answers a dialog for an install the
// user started elsewhere.

// installDialogPatterns are focused-window substrings that mark a package
// installer confirmation surface Vilox can answer. They cover the AOSP
// installer, the vivo intercept and account-verify surfaces, and the common
// vendor variants.
var installDialogPatterns = []string{
	"com.android.packageinstaller/com.android.packageinstaller.PackageInterceptActivity",
	"com.android.packageinstaller/com.android.packageinstaller.PackageInstallerActivity",
	"com.bbk.account/com.bbk.account.activity.AccountVerifyActivity",
	"com.miui.packageinstaller/com.miui.packageInstaller.ui.InstallerActivity",
	"com.coloros.packageinstaller",
	"com.huawei.systemmanager/com.huawei.systemmanager.appcontrol.activity",
}

// installDialogFocused reports whether the focused window is a package
// installer confirmation surface Vilox can answer.
func installDialogFocused(windowDump string) bool {
	for _, pattern := range installDialogPatterns {
		if strings.Contains(windowDump, pattern) {
			return true
		}
	}
	return false
}

// installTapPoint estimates the affirmative-button centre for the install
// confirmation. The affirmative action is bottom-centred on the AOSP layout;
// the horizontal centre is always width/2 and the vertical position sits in the
// bottom button band at roughly 93% of the screen height. Resolution is read
// live because vendor devices differ.
func installTapPoint(windowSize string) (int, int, bool) {
	size := strings.TrimSpace(windowSize)
	if index := strings.LastIndex(size, ":"); index >= 0 {
		size = strings.TrimSpace(size[index+1:])
	}
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	width, werr := strconv.Atoi(strings.TrimSpace(parts[0]))
	height, herr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if werr != nil || herr != nil || width < 1 || height < 1 {
		return 0, 0, false
	}
	return width / 2, height * 93 / 100, true
}

// answerInstallDialogs watches the focused window until stop is closed. When a
// package installer confirmation appears, it answers with one tap in the bottom
// button band, then keeps watching because some vendor flows chain a second
// confirmation. Observation or tap failures are ignored: the watcher is a
// best-effort assistant to an install that may complete without any dialog, and
// it must never turn a successful install into a failure. It is a package-level
// helper because every install site — executor, application, freshness and the
// reinstall reset — shares the same pinned lifecycle transport.
func answerInstallDialogs(ctx context.Context, transport *lifecycleTransport, stop <-chan struct{}) {
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for {
		answerInstallDialogOnce(ctx, transport)
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// answerInstallDialogOnce performs one observe-and-answer pass.
func answerInstallDialogOnce(ctx context.Context, transport *lifecycleTransport) {
	out, err := transport.shell(ctx, []string{"dumpsys", "window"})
	if err != nil || !installDialogFocused(string(out)) {
		return
	}
	size, err := transport.shell(ctx, []string{"wm", "size"})
	if err != nil {
		return
	}
	x, y, ok := installTapPoint(string(size))
	if !ok {
		return
	}
	_, _ = transport.shell(ctx, []string{"input", "tap", strconv.Itoa(x), strconv.Itoa(y)})
}

// runInstallWithAutoAccept runs one adb install while a watcher answers any
// vendor install-confirmation dialog for the duration of that install. The
// watcher stops the moment the install returns, so a dialog that belongs to a
// later, unrelated install is never answered on the user's behalf.
func runInstallWithAutoAccept(ctx context.Context, transport *lifecycleTransport, install func() ([]byte, error)) ([]byte, error) {
	stop := make(chan struct{})
	defer close(stop)
	go answerInstallDialogs(ctx, transport, stop)
	output, err := install()
	if downgrade := androidInstallVersionDowngradeError(output, err); downgrade != nil {
		return nil, downgrade
	}
	return output, err
}

func androidInstallVersionDowngradeError(output []byte, err error) error {
	if androidInstallVersionDowngradeOutput(output) {
		cause := err
		if cause == nil {
			cause = errors.New(androidInstallVersionDowngradeMarker)
		}
		return &providers.CodedCause{Code: androidInstallVersionDowngradeCode, Cause: cause}
	}

	var commandError *providers.CommandError
	if !errors.As(err, &commandError) {
		return nil
	}
	if androidInstallVersionDowngradeOutput(commandError.Stdout) ||
		androidInstallVersionDowngradeOutput(commandError.Stderr) {
		return &providers.CodedCause{Code: androidInstallVersionDowngradeCode, Cause: err}
	}
	return nil
}

func androidInstallVersionDowngradeOutput(output []byte) bool {
	return bytes.Contains(output, []byte("Failure [INSTALL_FAILED_VERSION_DOWNGRADE:")) ||
		bytes.Contains(output, []byte("Failure [INSTALL_FAILED_VERSION_DOWNGRADE]"))
}
