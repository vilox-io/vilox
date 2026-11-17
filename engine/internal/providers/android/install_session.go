package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var createdSession = regexp.MustCompile(`(?m)^Success: created install session \[([0-9]+)\]\s*$`)
var sessionHeader = regexp.MustCompile(`(?m)^\s{2}Session ([0-9]+):\s*$`)
var finalStatus = regexp.MustCompile(`mFinalStatus=(-?[0-9]+)(?:mFinalMessage|$)`)
var installRejection = regexp.MustCompile(`^Failure \[(INSTALL_FAILED_[A-Z0-9_]+)(?::[^\r\n]*)?\]$`)

// A PackageManager refusal is useful diagnostics, not permission to replay or
// to skip closing the recorded session. Truncated or interrupted output cannot
// establish even this narrower fact.
func installCommitFailure(out []byte, err error) (providers.PreparationResult, error) {
	result := providers.PreparationResult{Binding: map[string]any{"installCommitDiagnostic": installCommitDiagnostic(out, err)}}
	code := "ANDROID_INSTALL_SESSION_COMMIT_UNCONFIRMED"
	raw := strings.TrimSpace(string(out))
	complete := err == nil
	var failure *providers.CommandError
	if errors.As(err, &failure) && failure.ContextErr == nil && failure.Signal == nil && failure.ExitCode > 0 && failure.OutputComplete {
		complete = true
		raw = strings.TrimSpace(string(failure.Stdout))
		if raw == "" {
			raw = strings.TrimSpace(string(failure.Stderr))
		}
	}
	if match := installRejection.FindStringSubmatch(raw); complete && len(match) == 2 {
		code = "ANDROID_" + match[1]
		result.Binding["installCommitFailure"] = match[1]
	}
	return result, &providers.PrepareError{Code: code, Cause: err}
}

func (p *Provider) preparationInstall(ctx context.Context, r contracts.PreparationRecord, index int, transport *lifecycleTransport) (providers.PreparationResult, error) {
	snapshot := providers.BindingString(r, "artifactSnapshot")
	if hash, err := providers.ArtifactHash(snapshot); err != nil || hash != providers.Parameter(r, "artifactHash") {
		return providers.PreparationResult{}, errors.New("PREPARATION_SNAPSHOT_CHANGED")
	}
	info, err := os.Stat(snapshot)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	// Installer transactions have their own finite platform session. This
	// context is not a prerequisite for native execution sessions or cleanup.
	if r.Steps[index].Kind != "install_create" {
		transport.boot = providers.BindingString(r, "androidInstallBootIdentity")
		if !bootUUID.MatchString(transport.boot) {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_CONTEXT_REQUIRED")
		}
		if err = transport.verify(ctx); err != nil {
			return providers.PreparationResult{}, err
		}
	}
	switch r.Steps[index].Kind {
	case "install_create":
		boot, err := transportBoot(ctx, transport)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		out, err := transport.shell(ctx, []string{"pm", "install-create", "-r", "--user", providers.BindingString(r, "androidUserId"), "--pkg", "dev.vilox.mobile", "-S", strconv.FormatInt(info.Size(), 10)})
		if err != nil {
			return providers.PreparationResult{}, err
		}
		match := createdSession.FindSubmatch(out)
		if len(match) != 2 {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_SESSION_CREATE_UNCONFIRMED")
		}
		session := string(match[1])
		return providers.PreparationResult{Binding: map[string]any{"installSessionId": session, "androidInstallBootIdentity": boot}, Resources: providers.FinishedResources(r, index, "package-installer-session:"+session, true)}, nil
	case "install_write":
		session := providers.BindingString(r, "installSessionId")
		if _, err := strconv.ParseUint(session, 10, 32); err != nil {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_SESSION_RECEIPT_REQUIRED")
		}
		if info.Size() > 128<<20 {
			return providers.PreparationResult{}, errors.New("ANDROID_EXECUTOR_APK_SIZE_LIMIT")
		}
		bytes, err := os.ReadFile(snapshot)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "shell", "pm", "install-write", "-S", strconv.FormatInt(info.Size(), 10), session, "base.apk", "-"}, Stdin: bytes, Timeout: time.Minute})
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "Success") {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_SESSION_WRITE_UNCONFIRMED")
		}
		return providers.PreparationResult{}, nil
	case "install_commit":
		session := providers.BindingString(r, "installSessionId")
		if _, err := strconv.ParseUint(session, 10, 32); err != nil {
			return providers.PreparationResult{}, errors.New("ANDROID_INSTALL_SESSION_RECEIPT_REQUIRED")
		}
		// OEM install protection (for example vivo Super Care) can keep the
		// shell command open while the user confirms the package.  The
		// install session has already been sealed; give the platform enough
		// time to return its final receipt instead of turning a later success
		// into an unknown preparation effect at the generic 30s tool limit.
		out, err := providers.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    []string{"-t", transport.id, "shell", "pm", "install-commit", session},
			Timeout: 2 * time.Minute,
		})
		if err != nil || strings.TrimSpace(string(out)) != "Success" {
			return installCommitFailure(out, err)
		}
		return providers.PreparationResult{Binding: map[string]any{"installCommitReceipt": "package-session-commit:" + session + ":" + sha(out)}}, nil
	}
	return providers.PreparationResult{}, errors.New("UNKNOWN_INSTALL_SESSION_STEP")
}

// A missing package or session is not termination evidence. Require the exact
// recorded session in the platform's finalized history, with a non-pending result.
func finalizedInstallSession(dump, session string) (string, error) {
	start := strings.Index(dump, "Historical install sessions:")
	if start < 0 {
		return "", errors.New("ANDROID_INSTALL_SESSION_HISTORY_UNAVAILABLE")
	}
	history := dump[start:]
	headers := sessionHeader.FindAllStringSubmatchIndex(history, -1)
	matched := -1
	for i, h := range headers {
		if history[h[2]:h[3]] != session {
			continue
		}
		if matched >= 0 {
			return "", errors.New("ANDROID_INSTALL_SESSION_HISTORY_AMBIGUOUS")
		}
		matched = i
	}
	if matched < 0 {
		return "", errors.New("ANDROID_INSTALL_SESSION_FINAL_RECORD_MISSING")
	}
	end := len(history)
	if matched+1 < len(headers) {
		end = headers[matched+1][0]
	}
	block := strings.Join(strings.Fields(history[headers[matched][1]:end]), "")
	status := finalStatus.FindStringSubmatch(block)
	if !strings.Contains(block, "mDestroyed=true") || len(status) != 2 || status[1] == "0" {
		return "", errors.New("ANDROID_INSTALL_SESSION_NOT_FINAL")
	}
	return "package-installer-final:" + session + ":" + status[1], nil
}
func (p *Provider) closeInstallSession(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	session := providers.BindingString(r, "installSessionId")
	if _, err := strconv.ParseUint(session, 10, 32); err != nil {
		return "", errors.New("ANDROID_INSTALL_SESSION_RECEIPT_REQUIRED")
	}
	if receipt := providers.BindingString(r, "installCommitReceipt"); strings.HasPrefix(receipt, "package-session-commit:"+session+":") {
		return receipt, nil
	}
	transport, err := p.preparationTransport(r)
	if err == nil {
		transport.boot = providers.BindingString(r, "androidInstallBootIdentity")
		if !bootUUID.MatchString(transport.boot) {
			err = errors.New("ANDROID_INSTALL_CONTEXT_REQUIRED")
		} else {
			err = transport.verify(ctx)
		}
	}
	if err == nil {
		if user, userErr := p.currentUser(ctx, transport); userErr != nil || user != providers.BindingString(r, "androidUserId") {
			err = errors.New("APP_INSTALL_TRANSACTION_USER_CHANGED")
		}
	}
	if err != nil {
		return p.finalInstallSessionOnCurrentCarrier(ctx, r, session)
	}
	dump, err := transport.shell(ctx, []string{"dumpsys", "package", "installs"})
	if err != nil {
		return "", err
	}
	if proof, err := finalizedInstallSession(string(dump), session); err == nil {
		return proof, nil
	}
	// Abandon only our durably recorded session; never select another by package,
	// absence, a timestamp, or a guessed ID. It does not undo an installed package.
	out, err := transport.shell(ctx, []string{"pm", "install-abandon", session})
	if err != nil || strings.TrimSpace(string(out)) != "Success" {
		return "", errors.New("ANDROID_INSTALL_SESSION_CLOSURE_UNCONFIRMED")
	}
	// Abandon can defer destruction while verification owns the staging files.
	// Its Success acknowledges the request, not retirement of the installer.
	dump, err = transport.shell(ctx, []string{"dumpsys", "package", "installs"})
	if err != nil {
		return "", err
	}
	return finalizedInstallSession(string(dump), session)
}

// A USB re-enumeration can retire the original transport while the platform
// finishes its installer session. A newly pinned carrier may only read that
// exact finalized session on the same hardware, boot and user. It cannot adopt
// the old transport's authority to abandon a session or continue preparation.
func (p *Provider) finalInstallSessionOnCurrentCarrier(ctx context.Context, r contracts.PreparationRecord, session string) (string, error) {
	if _, err := p.preparationTransport(r); err != nil {
		return "", err
	}
	return p.readFinalInstallSession(ctx, r.BaseDevice, providers.BindingString(r, "androidInstallBootIdentity"), providers.BindingString(r, "androidUserId"), session)
}

// Final history is a read, independent of the original command's transport.
// Pin the recorded hardware/boot/user on both sides of the exact session read;
// this carrier never gains authority to mutate or resume the old transaction.
func (p *Provider) readFinalInstallSession(ctx context.Context, device contracts.Device, boot, user, session string) (string, error) {
	dump, _, err := p.readInstallSessions(ctx, device, boot, user, session)
	if err != nil {
		return "", err
	}
	return finalizedInstallSession(string(dump), session)
}

// The observation remains bound to the recorded hardware, boot and user even
// when the requested session is absent or its platform output is unrecognized.
func (p *Provider) readInstallSessions(ctx context.Context, device contracts.Device, boot, user, session string) ([]byte, *lifecycleTransport, error) {
	if id, err := strconv.ParseUint(session, 10, 32); err != nil || id == 0 || strconv.FormatUint(id, 10) != session {
		return nil, nil, errors.New("ANDROID_INSTALL_SESSION_RECEIPT_REQUIRED")
	}
	if id, err := strconv.ParseUint(user, 10, 32); err != nil || strconv.FormatUint(id, 10) != user || !bootUUID.MatchString(boot) {
		return nil, nil, errors.New("APP_INSTALL_TRANSACTION_BINDING_INVALID")
	}
	transport, err := p.pinTransport(ctx, device, boot)
	if err != nil {
		return nil, nil, err
	}
	if current, err := p.currentUser(ctx, transport); err != nil || current != user {
		return nil, nil, errors.New("APP_INSTALL_TRANSACTION_USER_CHANGED")
	}
	dump, err := transport.shell(ctx, []string{"dumpsys", "package", "installs"})
	if err != nil {
		return nil, nil, err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, nil, err
	}
	if current, err := p.currentUser(ctx, transport); err != nil || current != user {
		return nil, nil, errors.New("APP_INSTALL_TRANSACTION_USER_CHANGED")
	}
	return dump, transport, nil
}
