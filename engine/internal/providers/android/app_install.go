package android

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func appShellCommand(t *lifecycleTransport, args []string, timeout time.Duration) providers.Command {
	words := make([]string, len(args))
	for n, arg := range args {
		words[n] = shellWord(arg)
	}
	return providers.Command{Tool: t.provider.Tool, Args: []string{"-t", t.id, "shell", strings.Join(words, " ")}, Timeout: timeout}
}

// Generic App installation keeps the platform's exact transaction instead of
// hiding it inside adb install. The preparation path shares the same session
// receipt parsers; neither path invents finality from an abandon acknowledgement.
func (p *Provider) installApp(ctx context.Context, d contracts.Device, r providers.AppRequest, t *lifecycleTransport, commands providers.AppCommands, user string) (string, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return "", providers.RejectApp(errors.New("ANDROID_INSTALL_DEADLINE_REQUIRED"))
	}
	if err := p.ValidateInstallArtifact(ctx, d, r.AppID, r.Artifact); err != nil {
		return "", providers.RejectApp(err)
	}
	info, err := os.Stat(r.Artifact)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 {
		return "", providers.RejectApp(errors.New("APP_ARTIFACT_TYPE_OR_BUDGET"))
	}
	out, err := commands.Run(ctx, appShellCommand(t, []string{"pm", "install-create", "-r", "--user", user, "--pkg", r.AppID, "-S", strconv.FormatInt(info.Size(), 10)}, 30*time.Second))
	if err != nil {
		return "", err
	}
	matches := createdSession.FindAllSubmatch(out, -1)
	if len(matches) != 1 {
		return "", errors.New("ANDROID_INSTALL_SESSION_CREATE_UNCONFIRMED")
	}
	session := string(matches[0][1])
	if id, parseErr := strconv.ParseUint(session, 10, 32); parseErr != nil || id == 0 {
		return "", errors.New("ANDROID_INSTALL_SESSION_RECEIPT_INVALID")
	}
	if err = commands.Transaction("android-package-installer", map[string]string{"sessionId": session, "userId": user, "transportId": t.id, "hardware": t.identity, "boot": t.boot}); err != nil {
		return "", err
	}
	// APK transfer and the platform's commit receipt share the admitted
	// absolute deadline. A separate upload timer can terminate the stream
	// before that deadline, leaving the already-created session unresolved.
	write := appShellCommand(t, []string{"pm", "install-write", "-S", strconv.FormatInt(info.Size(), 10), session, "base.apk", "-"}, time.Until(deadline))
	out, err = commands.RunFile(ctx, write, r.Artifact)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "Success") {
		return "", errors.New("ANDROID_INSTALL_SESSION_WRITE_UNCONFIRMED")
	}
	out, err = commands.Run(ctx, appShellCommand(t, []string{"pm", "install-commit", session}, time.Until(deadline)))
	if err != nil || strings.TrimSpace(string(out)) != "Success" {
		raw := strings.TrimSpace(string(out))
		stdout, stderr := out, []byte(nil)
		complete := err == nil
		var failure *providers.CommandError
		if errors.As(err, &failure) && failure.OutputComplete && failure.ContextErr == nil && failure.Signal == nil && failure.ExitCode > 0 {
			complete = true
			stdout, stderr = failure.Stdout, failure.Stderr
			raw = strings.TrimSpace(string(failure.Stdout))
			if raw == "" {
				raw = strings.TrimSpace(string(failure.Stderr))
			}
		}
		if refused := installRejection.FindStringSubmatch(raw); complete && len(refused) == 2 {
			// Even an exact callback error must be backed by the original
			// session's real final history before releasing this transaction.
			if dump, readErr := t.shell(ctx, []string{"dumpsys", "package", "installs"}); readErr == nil {
				if proof, finalErr := finalizedInstallSession(string(dump), session); finalErr == nil {
					return "", &providers.AppTerminalError{Code: "ANDROID_" + refused[1], Proof: proof + ":" + refused[1], Stdout: stdout, Stderr: stderr}
				}
			}
		}
		return "", errors.New("ANDROID_INSTALL_SESSION_COMMIT_UNCONFIRMED")
	}
	if err = t.verify(ctx); err != nil {
		return "", err
	}
	return "package-session-commit:" + session + ":" + sha(out), nil
}

func validateAppInstallTransaction(d contracts.Device, r providers.AppRequest, transaction map[string]string) error {
	if r.Action != "install" || !providers.ValidAppID(r.AppID) || transaction["hardware"] != d.PlatformIdentityRef || !bootUUID.MatchString(transaction["boot"]) {
		return errors.New("APP_INSTALL_TRANSACTION_BINDING_INVALID")
	}
	for _, key := range []string{"sessionId", "transportId", "userId"} {
		value := transaction[key]
		bits := 32
		if key == "transportId" {
			bits = 64
		}
		id, err := strconv.ParseUint(value, 10, bits)
		if err != nil || strconv.FormatUint(id, 10) != value || (key != "userId" && id == 0) {
			return errors.New("APP_INSTALL_TRANSACTION_BINDING_INVALID")
		}
	}
	return nil
}

func (p *Provider) appInstallTransaction(ctx context.Context, d contracts.Device, r providers.AppRequest, transaction map[string]string) (*lifecycleTransport, error) {
	if err := validateAppInstallTransaction(d, r, transaction); err != nil {
		return nil, err
	}
	// Retirement is a separately admitted operation. A USB reconnect may change
	// the carrier, but never the recorded hardware, boot, user or session. Keep
	// the original transaction intact; commands journal this operation's carrier.
	t, err := p.pinTransport(ctx, d, transaction["boot"])
	if err != nil {
		return nil, err
	}
	user, err := p.currentUser(ctx, t)
	if err != nil || user != transaction["userId"] {
		return nil, errors.New("APP_INSTALL_TRANSACTION_USER_CHANGED")
	}
	return t, nil
}

func (p *Provider) InspectAppTransaction(ctx context.Context, d contracts.Device, r providers.AppRequest, transaction map[string]string) (string, error) {
	if err := validateAppInstallTransaction(d, r, transaction); err != nil {
		return "", err
	}
	return p.readFinalInstallSession(ctx, d, transaction["boot"], transaction["userId"], transaction["sessionId"])
}

func (p *Provider) RetireAppTransaction(ctx context.Context, d contracts.Device, r providers.AppRequest, transaction map[string]string, commands providers.AppCommands) (string, error) {
	t, err := p.appInstallTransaction(ctx, d, r, transaction)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if err = commands.Transaction("android-package-installer", transaction); err != nil {
		return "", providers.RejectApp(err)
	}
	dump, err := t.shell(ctx, []string{"dumpsys", "package", "installs"})
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if err = t.verify(ctx); err != nil {
		return "", providers.RejectApp(err)
	}
	if user, err := p.currentUser(ctx, t); err != nil || user != transaction["userId"] {
		return "", providers.RejectApp(errors.New("APP_INSTALL_TRANSACTION_USER_CHANGED"))
	}
	if proof, err := finalizedInstallSession(string(dump), transaction["sessionId"]); err == nil {
		return proof, nil
	}
	out, err := commands.Run(ctx, appShellCommand(t, []string{"pm", "install-abandon", transaction["sessionId"]}, 30*time.Second))
	if err != nil || strings.TrimSpace(string(out)) != "Success" {
		return "", errors.New("ANDROID_INSTALL_SESSION_CLOSURE_UNCONFIRMED")
	}
	// Acknowledgement is not finality. Do not retry abandon or poll away an
	// uncertain result; a later reconcile may read this exact final history.
	return p.readFinalInstallSession(ctx, d, transaction["boot"], transaction["userId"], transaction["sessionId"])
}
