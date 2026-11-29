package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

type preparationDisposeIntent struct {
	Owner   runnerDiagnosticOwner                     `json:"owner"`
	Request contracts.NativePreparationDisposeRequest `json:"request"`
}

type preparationDisposeResponse struct {
	State                string                                    `json:"state"`
	RequestWriteObserved *bool                                     `json:"requestWriteObserved,omitempty"`
	Response             *contracts.NativePreparationDisposeResult `json:"response,omitempty"`
	Error                string                                    `json:"error,omitempty"`
}

// A private once-only intent belongs to this exact preparation's original
// launcher. It precedes the write; its existence alone never means dispatched.
func createPreparationDisposeIntent(path string, intent preparationDisposeIntent) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(intent)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (p *Provider) disposePreparedNativeSource(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (proof string, resultErr error) {
	request := contracts.NativePreparationDisposeRequest{DeviceID: r.DeviceID, PreparationID: r.PreparationID, SessionID: r.CandidateDevice.SessionID}
	intent := preparationDisposeIntent{Owner: diagnosticOwner(r), Request: request}
	dir := p.runnerDiagnosticDir(r)
	intentPath, responsePath := filepath.Join(dir, "dispose-intent.json"), filepath.Join(dir, "dispose-response.json")
	prior, err := os.ReadFile(intentPath)
	if err == nil {
		var recorded preparationDisposeIntent
		if err := contracts.DecodeJSON(prior, &recorded); err != nil || recorded != intent {
			return "", errors.New("HARMONY_PREPARATION_DISPOSE_OWNER_CHANGED")
		}
		// Observe only the original source and reply. Never resend an intent,
		// including after an unknown write or an Engine/process restart.
		return p.observePreparationDispose(ctx, r, carrier, responsePath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// A prior close can retire the owned forward before this reverse-ordered
	// native-process resource is retried. If the original App is already gone,
	// do not recreate a transport merely to ask the absent process to dispose.
	// The existing OS-close path re-reads the original incarnation, installed
	// identity, complete App/SDK inventories and launchers before proving
	// already-exited closure.
	rows, rowsErr := p.nativeSourceProcessTable(ctx, carrier)
	if rowsErr != nil {
		return "", rowsErr
	}
	if !nativeSourceAppPresent(rows) {
		return p.closePreparedNativeSourceOS(ctx, r, carrier)
	}
	if err := nativeForwardRetirementBinding(r.CandidateDevice, r); err != nil {
		return "", err
	}
	port := providers.BindingInt(r, "forwardPort")
	if retiredNativeForward(r) {
		defer func() {
			closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			resultErr = errors.Join(resultErr, p.closeOwnedNativeForward(closed, carrier, port))
		}()
	}
	if err := p.restoreForwardMapping(ctx, carrier, port, "tcp:37191"); err != nil {
		return "", err
	}
	agent, err := providers.NewAgent(providers.BindingString(r, "endpoint"))
	if err != nil {
		return "", err
	}
	defer func() {
		closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, agent.Close(closed))
	}()
	if err := p.verifyOwnedNativeSourceHello(ctx, r, carrier, agent); err != nil {
		return "", err
	}
	if err := contracts.Validate("NativePreparationDisposeRequest", request); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := createPreparationDisposeIntent(intentPath, intent); err != nil {
		return "", err
	}
	var response contracts.NativePreparationDisposeResult
	callErr := agent.Call(ctx, "preparation/dispose", request, &response)
	result := preparationDisposeResponse{State: "unknown"}
	if callErr == nil && response.DeviceID == request.DeviceID && response.PreparationID == request.PreparationID && response.SessionID == request.SessionID && response.State == "accepted" {
		result.State, result.Response = "accepted", &response
		written := true
		result.RequestWriteObserved = &written
	} else {
		if callErr == nil {
			callErr = errors.New("HARMONY_PREPARATION_DISPOSE_RESPONSE_OWNER_CHANGED")
		}
		var transport *providers.TransportError
		if errors.As(callErr, &transport) {
			result.RequestWriteObserved = &transport.Written
			if !transport.Written {
				result.State = "not_dispatched"
			}
		}
		result.Error = callErr.Error()
	}
	if err := writeRunnerReceipt(responsePath, result); err != nil {
		return "", errors.Join(callErr, err)
	}
	if result.State == "not_dispatched" {
		return "", callErr
	}
	// An unknown HTTP reply stays unknown. Independent original Runner output
	// and process retirement may still prove source closure without a replay.
	proof, err = p.observePreparationDispose(ctx, r, carrier, responsePath)
	if err != nil {
		return "", errors.Join(callErr, err)
	}
	return proof, nil
}

func (p *Provider) observePreparationDispose(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, responsePath string) (string, error) {
	raw, err := os.ReadFile(responsePath)
	if err != nil {
		return "", errors.Join(errors.New("HARMONY_PREPARATION_DISPOSE_REPLY_UNRECORDED"), err)
	}
	var reply preparationDisposeResponse
	if err := contracts.DecodeJSON(raw, &reply); err != nil {
		return "", err
	}
	if reply.State != "accepted" && reply.State != "unknown" {
		return "", errors.New("HARMONY_PREPARATION_DISPOSE_NOT_DISPATCHED")
	}
	select {
	case <-p.Registry.Processes.ExitSignal(providers.ProcessKey(r)):
	case <-ctx.Done():
		return "", errors.Join(errors.New("HARMONY_PREPARATION_DISPOSE_UNCONFIRMED"), ctx.Err())
	}
	dir := p.runnerDiagnosticDir(r)
	raw, err = os.ReadFile(filepath.Join(dir, "terminal.json"))
	if err != nil {
		return "", err
	}
	var terminal runnerTerminal
	if err := contracts.DecodeJSON(raw, &terminal); err != nil {
		return "", err
	}
	if terminal.Owner != diagnosticOwner(r) || terminal.Version != "1" || terminal.State != "exited" || !terminal.ProducerClosed || terminal.StdoutCloseError != "" || terminal.StderrCloseError != "" {
		return "", errors.New("HARMONY_PREPARATION_DISPOSE_RUNNER_UNCONFIRMED")
	}
	// The host may receive an accepted disposal response and then exit before
	// the Runner can flush its final TestFinished records. Current App and
	// launcher absence are independent, stronger evidence that the source is
	// gone; never infer this from a missing terminal or partial output alone.
	if reply.State == "accepted" {
		if err := p.waitPreparationDisposeSourceAbsent(ctx, r, carrier); err == nil {
			if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
				return "", err
			}
			receipt, digestErr := json.Marshal(map[string]any{
				"terminal":        terminal,
				"response":        reply,
				"processAbsent":   true,
				"launchersAbsent": true,
			})
			if digestErr != nil {
				return "", digestErr
			}
			return "runner-preparation-disposed-after-accepted-host-exit:" + r.PreparationID + ":" + digest.Hash(receipt), nil
		}
	}
	if terminal.Error != "" {
		if terminal.Error != "signal: interrupt" || reply.State != "accepted" {
			return "", errors.New("HARMONY_PREPARATION_DISPOSE_RUNNER_UNCONFIRMED")
		}
		if err := p.waitPreparationDisposeSourceAbsent(ctx, r, carrier); err != nil {
			return "", err
		}
		if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
			return "", err
		}
		receipt, digestErr := json.Marshal(map[string]any{"terminal": terminal, "response": reply, "processAbsent": true, "launchersAbsent": true})
		if digestErr != nil {
			return "", digestErr
		}
		return "runner-preparation-disposed-after-host-exit:" + r.PreparationID + ":" + digest.Hash(receipt), nil
	}
	raw, err = os.ReadFile(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return "", err
	}
	stages := []string{"response_sent", "listener_closed", "runtime_disposed"}
	stage, finished, success := 0, false, false
	for _, line := range strings.Split(string(raw), "\n") {
		if stage < len(stages) && line == "VILOX_PREPARATION_DISPOSE "+r.PreparationID+" "+stages[stage] {
			stage++
		}
		if stage == len(stages) && line == "TestFinished-ResultCode: 0" {
			success = true
		}
		fields := strings.Fields(line)
		if success && len(fields) == 7 && fields[0] == "TestFinished-ResultMsg:" && fields[1] == "VILOX_CLOSED" && fields[2] == r.PreparationID && fields[3] == "outputDrained=true" && strings.HasPrefix(fields[4], "outputQueued=") && strings.HasPrefix(fields[5], "outputPrinted=") && fields[6] == "outputFailed=0" {
			queued, qErr := strconv.ParseUint(strings.TrimPrefix(fields[4], "outputQueued="), 10, 64)
			printed, pErr := strconv.ParseUint(strings.TrimPrefix(fields[5], "outputPrinted="), 10, 64)
			finished = qErr == nil && pErr == nil && queued == printed
		}
	}
	if stage != len(stages) || !finished || !success {
		return "", errors.New("HARMONY_PREPARATION_DISPOSE_FINISH_TEST_UNCONFIRMED")
	}
	return "runner-preparation-disposed:" + r.PreparationID + ":" + digest.Hash(raw), nil
}

func (p *Provider) waitPreparationDisposeSourceAbsent(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	absentFrontiers := 0
	for {
		rows, err := p.nativeSourceProcessTable(ctx, carrier)
		if err != nil {
			return err
		}
		if !nativeSourceAppPresent(rows) && p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows) == nil {
			absentFrontiers++
			if absentFrontiers == 2 {
				return nil
			}
		} else {
			absentFrontiers = 0
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT"), ctx.Err())
		case <-ticker.C:
		}
	}
}
