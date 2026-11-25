package harmony

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

type publicAAObserver struct {
	AA    publicAAProcess `json:"aa"`
	Shell publicAAProcess `json:"shell"`
}

type publicAAProcess struct {
	PID           int    `json:"pid"`
	ParentPID     int    `json:"parentPid"`
	Birth         uint64 `json:"birth"`
	ArgumentsHash string `json:"argumentsSha256"`
}

// aa test dispatches StartUserTest once and then waits for TestFinished.
// Require that this exact launch reached serving and has no remaining host
// sender. Process names or a wait state alone cannot prove either fact.
func (p *Provider) observePublicAAObserver(ctx context.Context, r contracts.PreparationRecord, intent preparationOSCloseIntent, rows map[int]string) (*publicAAObserver, error) {
	if providers.BindingString(r, "harmonyUiTestBackend") != "public-api26" || r.BaseDevice.Kind != "physical" ||
		confirmedNativeSourceStartup(r) != nil || !intent.StopRequired || intent.ScopeBasis != osCloseOriginalIncarnation {
		return nil, errHarmonyNativeLauncherStillPresent
	}
	observer, err := p.observeAACompletionWaiter(ctx, r, intent.Scope.Device, rows)
	if err != nil {
		return nil, err
	}
	sdkBorn, err := strconv.ParseUint(intent.OriginalSource.Start, 10, 64)
	if err != nil || observer.AA.Birth > sdkBorn {
		return nil, errHarmonyNativeLauncherStillPresent
	}
	return observer, nil
}

func (p *Provider) observeAACompletionWaiter(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, rows map[int]string) (*publicAAObserver, error) {
	if err := p.confirmRunnerServed(r); err != nil {
		return nil, err
	}
	_, bootstrap, err := p.LoadBootstrap(r)
	if err != nil {
		return nil, err
	}
	expected := harmonyRunnerArgs(r.PreparationID, bootstrap)
	var observer *publicAAObserver
	for pid, name := range rows {
		if name != "aa" {
			continue
		}
		child, args, err := p.readPublicAAProcess(ctx, carrier, pid, "aa")
		if err != nil {
			return nil, err
		}
		if args[0] != "aa" && args[0] != "/system/bin/aa" || !slices.Equal(args[1:], expected) {
			continue
		}
		if observer != nil || rows[child.ParentPID] != "sh" {
			return nil, errHarmonyNativeLauncherStillPresent
		}
		shell, shellArgs, err := p.readPublicAAProcess(ctx, carrier, child.ParentPID, "sh")
		if err != nil {
			return nil, err
		}
		words := append([]string{"aa"}, expected...)
		for i := range words {
			words[i] = word(words[i])
		}
		// No suffix, second command, queued relaunch, or alternate bootstrap.
		if !slices.Equal(shellArgs, []string{"/bin/sh", "-c", strings.Join(words, " ")}) {
			return nil, errHarmonyNativeLauncherStillPresent
		}
		observer = &publicAAObserver{AA: child, Shell: shell}
	}
	if observer == nil || observer.Shell.Birth > observer.AA.Birth {
		return nil, errHarmonyNativeLauncherStillPresent
	}
	other := make(map[int]string, len(rows)-2)
	for pid, name := range rows {
		if pid != observer.AA.PID && pid != observer.Shell.PID {
			other[pid] = name
		}
	}
	if err := p.confirmNativeLaunchersAbsent(ctx, r, carrier, other); err != nil {
		return nil, err
	}
	return observer, nil
}

func (p *Provider) confirmRunnerServed(r contracts.PreparationRecord) error {
	dir := p.runnerDiagnosticDir(r)
	terminalRaw, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
	var terminal runnerTerminal
	if err != nil || contracts.DecodeJSON(terminalRaw, &terminal) != nil ||
		terminal.Version != "1" || terminal.Owner != diagnosticOwner(r) || terminal.State != "exited" || !terminal.ProducerClosed ||
		terminal.StdoutCloseError != "" || terminal.StderrCloseError != "" {
		return errors.Join(err, errors.New("HARMONY_PUBLIC_RUNNER_HOST_EXIT_UNCONFIRMED"))
	}
	stream, err := os.Open(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return err
	}
	defer stream.Close()
	lines := bufio.NewScanner(stream)
	for i := 0; i < 16 && lines.Scan(); i++ {
		if lines.Text() == "VILOX_STAGE "+r.PreparationID+" serving" {
			return nil
		}
	}
	return errors.Join(lines.Err(), errors.New("HARMONY_PUBLIC_RUNNER_SERVING_UNCONFIRMED"))
}

func (p *Provider) readPublicAAProcess(ctx context.Context, carrier contracts.Device, pid int, name string) (publicAAProcess, []string, error) {
	var process publicAAProcess
	path := "/proc/" + strconv.Itoa(pid)
	stat, err := p.shell(ctx, carrier, []string{"cat", path + "/stat"})
	if err != nil {
		return process, nil, err
	}
	prefix := strconv.Itoa(pid) + " (" + name + ") "
	fields := strings.Fields(strings.TrimPrefix(string(stat), prefix))
	if !strings.HasPrefix(string(stat), prefix) || len(fields) < 20 {
		return process, nil, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_IDENTITY_UNCONFIRMED")
	}
	parent, parentErr := strconv.Atoi(fields[1])
	birth, birthErr := strconv.ParseUint(fields[19], 10, 64)
	if parentErr != nil || parent <= 0 || birthErr != nil || birth == 0 {
		return process, nil, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_IDENTITY_UNCONFIRMED")
	}
	raw, err := p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", path + "/cmdline"})
	if err != nil {
		return process, nil, err
	}
	args, err := uiTestProcessArguments(raw)
	if err != nil {
		return process, nil, err
	}
	start, err := p.uiTestProcessStart(ctx, carrier, pid)
	if err != nil || start != fields[19] {
		return process, nil, errors.Join(err, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_CHANGED"))
	}
	return publicAAProcess{pid, parent, birth, digest.Hash([]byte(strings.Join(args, "\x00") + "\x00"))}, args, nil
}

func (o publicAAObserver) matches(intent preparationOSCloseIntent, rows map[int]string) bool {
	sdkBorn, err := strconv.ParseUint(intent.OriginalSource.Start, 10, 64)
	return err == nil && intent.ScopeBasis == osCloseOriginalIncarnation && intent.StopRequired &&
		o.AA.PID > 0 && o.Shell.PID > 0 && o.AA.ParentPID == o.Shell.PID &&
		o.Shell.Birth > 0 && o.Shell.Birth <= o.AA.Birth && o.AA.Birth <= sdkBorn &&
		rows[o.AA.PID] == "aa" && rows[o.Shell.PID] == "sh" &&
		len(o.AA.ArgumentsHash) == hex.EncodedLen(32) && len(o.Shell.ArgumentsHash) == hex.EncodedLen(32)
}

func (p *Provider) verifyPublicAAObserver(ctx context.Context, r contracts.PreparationRecord, intent preparationOSCloseIntent, observer publicAAObserver) error {
	carrier := intent.Scope.Device
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return err
	}
	if !observer.matches(intent, rows) || nativeSourceAppPresent(rows) {
		return errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_CHANGED")
	}
	aa, _, err := p.readPublicAAProcess(ctx, carrier, observer.AA.PID, "aa")
	if err != nil || aa != observer.AA {
		return errors.Join(err, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_CHANGED"))
	}
	shell, _, err := p.readPublicAAProcess(ctx, carrier, observer.Shell.PID, "sh")
	if err != nil || shell != observer.Shell {
		return errors.Join(err, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_CHANGED"))
	}
	delete(rows, aa.PID)
	delete(rows, shell.PID)
	if err := p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows); err != nil {
		return err
	}
	return p.confirmPublicUiTestClosed(ctx, r, carrier)
}

func validateOSCloseSource(intent preparationOSCloseIntent, observation preparationOSCloseObservation) error {
	if observation.CompletionObserver == nil {
		return validateHarmonyReplacementSource(intent.Scope, observation.Source, false)
	}
	rows, err := completeProcessTable([]byte(observation.Source.Processes))
	if err != nil || observation.Source.LaunchersAbsent || !observation.CommandProducersClosed ||
		!observation.CompletionObserver.matches(intent, rows) {
		return errors.Join(err, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_UNCONFIRMED"))
	}
	return validateHarmonySourceInventory(intent.Scope, observation.Source, false)
}
