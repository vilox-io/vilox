package android

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// Android executor package versions are monotonic at build time because the
// platform refuses lower versionCodes as downgrades. Equality means this exact
// payload is already installed; finer executor identity is verified from the
// native source hash after the runner starts.
func (p *Provider) preparationInstall(ctx context.Context, r contracts.PreparationRecord, _ int, transport *lifecycleTransport) (providers.PreparationResult, error) {
	snapshot := providers.BindingString(r, "artifactSnapshot")
	info, err := os.Stat(snapshot)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if info.Size() > 128<<20 {
		return providers.PreparationResult{}, errors.New("ANDROID_EXECUTOR_APK_SIZE_LIMIT")
	}
	artifactVersion, err := androidAPKVersionCode(snapshot)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	installed, err := androidInstalledVersionCode(ctx, transport, "dev.vilox.mobile")
	if err != nil {
		return providers.PreparationResult{}, err
	}
	expected, err := p.prepareSigning(ctx, r, snapshot, installed != artifactVersion)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if installed == artifactVersion {
		return providers.PreparationResult{}, p.verifyInstalledSignature(ctx, transport, r, expected)
	}
	user := providers.BindingString(r, "androidUserId")
	out, err := runInstallWithAutoAccept(ctx, transport, func() ([]byte, error) {
		return transport.run(ctx, []string{"install", "-r", "--user", user, snapshot}, 2*time.Minute)
	})
	if err != nil {
		if androidSignatureConflict(installFailureText(err)) {
			return providers.PreparationResult{}, androidSignatureMigrationError(r, errors.New(androidExecutorSignatureMismatch))
		}
		if blocked, detectErr := androidInstallAuthorizationBlocked(ctx, transport); detectErr == nil && blocked {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_AUTHORIZATION_REQUIRED")
		}
		return providers.PreparationResult{}, err
	}
	if !installSucceeded(out) {
		if androidSignatureConflict(string(out)) {
			return providers.PreparationResult{}, androidSignatureMigrationError(r, errors.New(androidExecutorSignatureMismatch))
		}
		if strings.Contains(string(out), "INSTALL_FAILED_ABORTED") || strings.Contains(string(out), "User rejected permissions") {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_AUTHORIZATION_REQUIRED")
		}
		if blocked, detectErr := androidInstallAuthorizationBlocked(ctx, transport); detectErr == nil && blocked {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_AUTHORIZATION_REQUIRED")
		}
		return providers.PreparationResult{}, errors.New(strings.TrimSpace(string(out)))
	}
	after, err := androidInstalledVersionCode(ctx, transport, "dev.vilox.mobile")
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if after != artifactVersion {
		return providers.PreparationResult{}, fmt.Errorf("ANDROID_EXECUTOR_VERSION_MISMATCH installed versionCode %d after install, artifact versionCode %d", after, artifactVersion)
	}
	if err := p.verifyInstalledSignature(ctx, transport, r, expected); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{}, nil
}

const androidExecutorSignatureMismatch = "ANDROID_EXECUTOR_SIGNATURE_MISMATCH"

func androidSignatureMigrationError(record contracts.PreparationRecord, cause error) error {
	target := "--workspace " + shellWord(record.WorkspaceID) + " --device-id " + shellWord(record.DeviceID)
	return fmt.Errorf("%w dev.vilox.mobile uses a different signing key. Use the original key to upgrade in place. "+
		"Switching keys requires a manual uninstall. This deletes the app's data and revokes its permissions for the current Android user. "+
		"Only if you accept this, run\nvilox app uninstall %s --app-id dev.vilox.mobile\n"+
		"After it succeeds, prepare again. For the bundled APK, run\nvilox device prepare %s",
		cause, target, target)
}

// A cross-key executor update is a package-manager refusal, not a device
// failure. Report the ownership decision explicitly and never uninstall on the
// user's behalf: uninstalling the executor discards the trust decision they
// already made for that package.
func androidSignatureConflict(output string) bool {
	return strings.Contains(output, "INSTALL_FAILED_UPDATE_INCOMPATIBLE") ||
		strings.Contains(output, "INSTALL_PARSE_FAILED_INCONSISTENT_CERTIFICATES") ||
		strings.Contains(output, "signatures do not match previously installed version")
}

func installFailureText(err error) string {
	var failure *providers.CommandError
	if errors.As(err, &failure) {
		return string(failure.Stdout) + string(failure.Stderr)
	}
	return ""
}

// androidInstallAuthorizationBlocked recognizes the platform package
// installer's own authorization surface. Vendor builds may require a manual
// account or risk confirmation before adb installation can finish; Vilox must
// report that ownership boundary instead of misreading it as a dead device.
func androidInstallAuthorizationBlocked(ctx context.Context, transport *lifecycleTransport) (bool, error) {
	out, err := transport.shell(ctx, []string{"dumpsys", "window"})
	if err != nil {
		return false, err
	}
	text := string(out)
	return strings.Contains(text, "com.android.packageinstaller/com.android.packageinstaller.PackageInterceptActivity") ||
		strings.Contains(text, "com.bbk.account/com.bbk.account.activity.AccountVerifyActivity"), nil
}

func androidAPKVersionCode(artifact string) (int64, error) {
	tool, err := androidAAPT()
	if err != nil {
		return 0, err
	}
	out, err := providers.Run(context.Background(), providers.Command{Tool: tool, Args: []string{"dump", "badging", artifact}, Timeout: 30 * time.Second})
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(out)) {
		if !strings.HasPrefix(line, "package: ") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if value, ok := strings.CutPrefix(field, "versionCode='"); ok {
				code, err := strconv.ParseInt(strings.TrimSuffix(value, "'"), 10, 32)
				if err != nil {
					return 0, errors.New("ANDROID_APK_VERSION_INVALID")
				}
				return code, nil
			}
		}
	}
	return 0, errors.New("ANDROID_APK_VERSION_MISSING")
}

func androidAAPT() (string, error) {
	home := os.Getenv("ANDROID_HOME")
	if home == "" {
		if userHome, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(userHome, "Android", "sdk")
		}
	}
	if home == "" {
		return "", errors.New("ANDROID_HOME_REQUIRED")
	}
	entries, err := os.ReadDir(filepath.Join(home, "build-tools"))
	if err != nil {
		return "", err
	}
	best := ""
	bestVersion := []int{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version := []int{}
		valid := true
		for _, part := range strings.Split(entry.Name(), ".") {
			number, err := strconv.Atoi(part)
			if err != nil {
				valid = false
				break
			}
			version = append(version, number)
		}
		if !valid {
			continue
		}
		candidate := filepath.Join(home, "build-tools", entry.Name(), "aapt")
		if info, err := os.Stat(candidate); err != nil || info.IsDir() {
			continue
		}
		if len(bestVersion) == 0 || compareVersions(version, bestVersion) > 0 {
			best = candidate
			bestVersion = version
		}
	}
	if best == "" {
		return "", errors.New("ANDROID_AAPT_MISSING")
	}
	return best, nil
}

func compareVersions(left, right []int) int {
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			return left[index] - right[index]
		}
	}
	return len(left) - len(right)
}

func androidInstalledVersionCode(ctx context.Context, transport *lifecycleTransport, packageID string) (int64, error) {
	out, err := transport.shell(ctx, []string{"dumpsys", "package", packageID})
	if err != nil {
		// The package being absent is ordinary state, not a failure: the first
		// preparation on any device takes this path.
		if strings.Contains(string(out), "Unable to find package") {
			return 0, nil
		}
		return 0, err
	}
	for line := range strings.Lines(string(out)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "versionCode="); ok {
			fields := strings.Fields(value)
			if len(fields) == 0 {
				break
			}
			return strconv.ParseInt(fields[0], 10, 32)
		}
	}
	return 0, nil
}
