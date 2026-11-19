package harmony

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

type aaObserverRetirement struct {
	OperationID string `json:"operationId"`
	PID         int    `json:"pid"`
	Start       string `json:"start"`
	UID         string `json:"uid"`
	Arguments   string `json:"argumentsSha256"`
	State       string `json:"state"`
	ExitCode    *int   `json:"exitCode,omitempty"`
}

// aa test can wait indefinitely for TestFinished even after the App and its
// UI-test daemon exit. Its marker is useful for finding an unresolved
// launcher, but is not sufficient to authorize a signal. Match the full
// original launch with its preparation credential. Recheck its kernel name,
// HDC shell ownership, process birth and original arguments on the device.
func (p *Provider) retireOriginalAAObserver(ctx context.Context, r contracts.PreparationRecord, intent preparationOSCloseIntent, inventory string) (*aaObserverRetirement, error) {
	carrier := intent.Scope.Device
	path := filepath.Join(p.runnerDiagnosticDir(r), "os-close-aa-observer-intent.json")
	if raw, err := os.ReadFile(path); err == nil {
		var saved aaObserverRetirement
		if contracts.DecodeJSON(raw, &saved) != nil || saved.OperationID != intent.OperationID {
			return nil, errors.New("HARMONY_AA_OBSERVER_OWNER_CHANGED")
		}
		return &saved, p.observeAAObserverRetirement(ctx, intent, &saved)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	_, bootstrap, err := p.LoadBootstrap(r)
	if err != nil {
		return nil, err
	}
	rows, err := completeProcessTable([]byte(inventory))
	if err != nil {
		return nil, err
	}
	expected := "\x00" + strings.Join(harmonyRunnerArgs(r.PreparationID, bootstrap), "\x00") + "\x00"
	var owned *aaObserverRetirement
	for pid, name := range rows {
		if name != "aa" {
			continue
		}
		candidate, err := p.uiTestProcessIdentity(ctx, carrier, pid)
		if err != nil {
			return nil, err
		}
		argv, err := hex.DecodeString(candidate.Arguments)
		if err != nil {
			return nil, err
		}
		if string(argv) != "aa"+expected && string(argv) != "/system/bin/aa"+expected {
			continue
		}
		if owned != nil {
			return nil, errors.New("HARMONY_AA_OBSERVER_OWNER_AMBIGUOUS")
		}
		owned = &aaObserverRetirement{OperationID: intent.OperationID, PID: pid, Start: candidate.Start, Arguments: digest.Hash(argv), State: "unknown"}
	}
	if owned == nil {
		return nil, errHarmonyNativeLauncherStillPresent
	}
	pid := strconv.Itoa(owned.PID)
	uid, err := p.ownedAAUser(ctx, intent, pid)
	if err != nil {
		return nil, err
	}
	owned.UID = uid
	if err := p.replacementPackageScope(ctx, intent.Scope, true); err != nil {
		return nil, err
	}
	processes, err := p.replacementPackageProcesses(ctx, carrier, intent.Scope.Harmony.UID)
	if err != nil || len(processes) != 0 {
		return nil, errors.Join(err, errors.New("HARMONY_AA_OBSERVER_APP_STILL_PRESENT"))
	}
	sdk, err := p.replacementSDKProcesses(ctx, carrier, intent.Scope.Harmony.UID)
	if err != nil || len(sdk) != 0 {
		return nil, errors.Join(err, errors.New("HARMONY_AA_OBSERVER_SDK_STILL_PRESENT"))
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Persist the once-only intent before dispatch. A lost reply never sends
	// TERM a second time; the ordinary exit census can settle the source.
	if err := createRunnerReceipt(path, owned); err != nil {
		return nil, err
	}
	directory, receiptOwner := aaObserverReceiptIdentity(intent, *owned)
	dir := word(directory)
	// An HDC caller can disappear after the shell started. Claim the remote
	// gate before signalling and publish the result on the phone, independently
	// of the HDC reply. A later close may only read this original command.
	script := "umask 077\nmkdir " + dir + " || exit 71\nprintf '%s' " + word(receiptOwner) + " > " + dir + "/owner || exit 71\n" +
		"retire_observer() {\nset -f\nproc=/proc/" + pid + "\n" +
		"[ \"$(id -u)\" = " + word(uid) + " ] && [ \"$(cat \"$proc/comm\")\" = aa ] || return 72\n" +
		"process_user=$(grep '^Uid:' \"$proc/status\") || return 72\nset -- $process_user\n" +
		"[ \"$#\" = 5 ] && [ \"$*\" = " + word("Uid: "+strings.TrimSpace(strings.Repeat(uid+" ", 4))) + " ] || return 72\n" +
		"args=$(sha256sum \"$proc/cmdline\") || return 73\n" +
		"[ \"${args%% *}\" = " + word(owned.Arguments) + " ] || return 73\n" +
		"birth=$(cat \"$proc/stat\") || return 74\n" +
		"set -- ${birth##*) }\n[ \"${20:-}\" = " + word(owned.Start) + " ] || return 74\n" +
		"kill -TERM " + pid + " || return 75\n}\n" +
		"retire_observer > " + dir + "/term.out 2>&1\n" +
		"printf '%s' \"$?\" > " + dir + "/term.exit.tmp || exit 71\n" +
		"mv " + dir + "/term.exit.tmp " + dir + "/term.exit || exit 71"
	_, dispatchErr := p.shell(ctx, carrier, []string{"sh", "-c", script})
	if err := p.observeAAObserverRetirement(ctx, intent, owned); err != nil {
		return owned, errors.Join(err, dispatchErr)
	}
	return owned, nil
}

func aaObserverReceiptIdentity(intent preparationOSCloseIntent, observer aaObserverRetirement) (directory, owner string) {
	return harmonyReplacementDirectory(intent.Scope) + "-aa",
		digest.Hash([]byte(strings.Join([]string{harmonyReplacementHash(intent.Scope), observer.OperationID,
			strconv.Itoa(observer.PID), observer.Start, observer.UID, observer.Arguments}, "\x00")))
}

func (p *Provider) observeAAObserverRetirement(ctx context.Context, intent preparationOSCloseIntent, observer *aaObserverRetirement) error {
	directory, owner := aaObserverReceiptIdentity(intent, *observer)
	receipt, err := p.readRemoteCommandReceipt(ctx, intent.Scope.Device, directory, owner, "term")
	if err != nil {
		return errors.Join(errors.New("HARMONY_AA_OBSERVER_RETIREMENT_UNCONFIRMED"), err)
	}
	observer.ExitCode = &receipt.Exit
	switch receipt.Exit {
	case 0:
		observer.State = "term_sent"
		return nil // The caller must still take a complete source census.
	case 72, 73, 74:
		observer.State = "identity_rejected"
		return errors.New("HARMONY_AA_OBSERVER_IDENTITY_REJECTED")
	case 75:
		observer.State = "signal_rejected"
		return errors.New("HARMONY_AA_OBSERVER_SIGNAL_REJECTED")
	default:
		return errors.New("HARMONY_AA_OBSERVER_RETIREMENT_UNCONFIRMED")
	}
}

func (p *Provider) ownedAAUser(ctx context.Context, intent preparationOSCloseIntent, pid string) (string, error) {
	// Physical devices need not expose /proc/PID/exe to HDC. The launch is
	// owned by this shell user, not by the App UID or a privileged daemon.
	raw, err := p.shell(ctx, intent.Scope.Device, []string{"id", "-u"})
	uid := strings.TrimSpace(string(raw))
	number, parseErr := strconv.ParseUint(uid, 10, 32)
	if err != nil || parseErr != nil || strconv.FormatUint(number, 10) != uid || number == 0 {
		return "", errors.Join(err, errors.New("HARMONY_AA_SHELL_USER_UNCONFIRMED"))
	}
	raw, err = p.shell(ctx, intent.Scope.Device, []string{"grep", "^Uid:", "/proc/" + pid + "/status"})
	fields := strings.Fields(string(raw))
	if err != nil || len(fields) != 5 || fields[0] != "Uid:" || fields[1] != uid || fields[2] != uid || fields[3] != uid || fields[4] != uid {
		return "", errors.Join(err, errors.New("HARMONY_AA_OBSERVER_USER_UNCONFIRMED"))
	}
	return uid, nil
}
