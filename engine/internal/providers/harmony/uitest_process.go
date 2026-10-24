package harmony

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
)

type uiTestArguments struct {
	PID  int
	Args []string
}

// HDC text truncates embedded NULs. Read every UiTest argv through an encoded
// proc file; a missing/truncated row is never a process-absence proof.
func (p *Provider) uiTestProcesses(ctx context.Context, carrier contracts.Device) ([]uiTestArguments, error) {
	raw, err := p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return nil, err
	}
	rows, err := completeProcessTable(raw)
	if err != nil {
		return nil, err
	}
	result := []uiTestArguments{}
	for pid, name := range rows {
		if name != "uitest" {
			continue
		}
		raw, err := p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + strconv.Itoa(pid) + "/cmdline"})
		if err != nil {
			return nil, err
		}
		args, err := uiTestProcessArguments(raw)
		if err != nil {
			return nil, err
		}
		if len(args) < 2 || filepath.Base(args[0]) != "uitest" {
			return nil, errors.New("HARMONY_UITEST_PROCESS_IDENTITY_UNCONFIRMED")
		}
		result = append(result, uiTestArguments{pid, args})
	}
	return result, nil
}

func completeProcessTable(raw []byte) (map[int]string, error) {
	failure := errors.New("HARMONY_UITEST_PROCESS_INVENTORY_INVALID")
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return nil, failure
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return nil, failure
	}
	rows := map[int]string{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, failure
		}
		pid, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil || pid < 1 || strconv.FormatUint(pid, 10) != fields[0] || rows[int(pid)] != "" {
			return nil, failure
		}
		rows[int(pid)] = fields[1]
	}
	return rows, nil
}

type publicUiTestSession struct {
	AppPID    int    `json:"appPID"`
	AppStart  string `json:"appStart"`
	AppUID    string `json:"appUID"`
	PID       int    `json:"pid"`
	Start     string `json:"start"`
	Arguments string `json:"arguments"`
	Token     string `json:"token"`
}

// Called only after the current source/controller hello has matched. A failed
// observation may still retain these OS facts solely to close the failed source.
// The SDK token is taken from the real daemon argv, not a guessed storage area.
func (p *Provider) publicUiTestSource(ctx context.Context, r contracts.PreparationRecord) (publicUiTestSession, error) {
	failure := errors.New("HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED")
	d := r.BaseDevice
	raw, err := p.shell(ctx, d, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil || len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return publicUiTestSession{}, failure
	}
	processes, err := webview.ProcessTable(raw, "dev.vilox.mobile")
	if err != nil {
		return publicUiTestSession{}, failure
	}
	var app webview.LinuxProcess
	for _, process := range processes {
		if process.Name == "dev.vilox.mobile" {
			app = process
		}
	}
	pid, err := strconv.Atoi(app.PID)
	if err != nil || pid < 1 {
		return publicUiTestSession{}, failure
	}
	start, err := p.uiTestProcessStart(ctx, d, pid)
	if err != nil {
		return publicUiTestSession{}, err
	}
	raw, err = p.shell(ctx, d, []string{"cat", "/proc/" + app.PID + "/status"})
	if err != nil {
		return publicUiTestSession{}, err
	}
	uid, err := webview.ProcessUID(raw)
	if err != nil || uid != app.UID {
		return publicUiTestSession{}, failure
	}
	all, err := p.uiTestProcesses(ctx, d)
	if err != nil {
		return publicUiTestSession{}, err
	}
	var source publicUiTestSession
	for _, process := range all {
		if len(process.Args) != 3 || process.Args[1] != "start-daemon" {
			continue
		}
		token := strings.Split(process.Args[2], "@")
		if len(token) != 4 || token[0] != "dev.vilox.mobile" || token[1] != app.PID || token[2] != uid {
			continue
		}
		area, err := strconv.ParseUint(token[3], 10, 8)
		if err != nil || area > 4 || strconv.FormatUint(area, 10) != token[3] || source.PID != 0 {
			return publicUiTestSession{}, failure
		}
		identity, err := p.uiTestProcessIdentity(ctx, d, process.PID)
		if err != nil {
			return publicUiTestSession{}, err
		}
		expected := hex.EncodeToString([]byte(strings.Join(process.Args, "\x00") + "\x00"))
		if identity.Arguments != expected {
			return publicUiTestSession{}, failure
		}
		source = publicUiTestSession{pid, start, uid, process.PID, identity.Start, identity.Arguments, process.Args[2]}
	}
	if source.PID == 0 {
		return source, failure
	}
	after, err := p.uiTestProcessStart(ctx, d, pid)
	if err != nil || after != start {
		return publicUiTestSession{}, failure
	}
	if err := p.verifyPreparationIdentity(ctx, r); err != nil {
		return publicUiTestSession{}, err
	}
	return source, nil
}

// The SDK exits its daemon after peer death. Stopping Mobile is not that proof:
// explicitly read the complete daemon inventory after force-stop. This never
// sends a signal to an unrelated daemon, or treats a failed proc read as absence.
func (p *Provider) confirmPublicUiTestClosed(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	if saved, exists := r.BindingProof["harmonyPublicSession"]; exists {
		raw, err := json.Marshal(saved)
		var source publicUiTestSession
		if err != nil || contracts.DecodeJSON(raw, &source) != nil || source.PID < 1 || source.Start == "" {
			return errors.New("HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED")
		}
		raw, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
		if err != nil {
			return err
		}
		rows, err := completeProcessTable(raw)
		if err != nil {
			return err
		}
		if rows[source.PID] != "" {
			start, err := p.uiTestProcessStart(ctx, carrier, source.PID)
			if err != nil {
				return err
			}
			if start == source.Start {
				return errors.New("HARMONY_PUBLIC_UITEST_PROCESS_STILL_PRESENT")
			}
		}
	} else {
		// A launch which failed before source qualification can have started an
		// SDK daemon with an unrecognized vendor name/token. Its absence cannot
		// be inferred from a filtered inventory. Keep that source unresolved.
		declared := false
		for _, step := range r.Steps {
			if step.Kind == "launch" {
				declared = true
				if step.State != "planned" {
					return errors.New("HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED")
				}
			}
		}
		if !declared {
			return errors.New("HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED")
		}
	}
	return nil
}

func (p *Provider) uiTestProcessIdentity(ctx context.Context, carrier contracts.Device, pid int) (uiTestProcess, error) {
	before, err := p.uiTestProcessStart(ctx, carrier, pid)
	if err != nil {
		return uiTestProcess{}, err
	}
	raw, err := p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + strconv.Itoa(pid) + "/cmdline"})
	if err != nil {
		return uiTestProcess{}, err
	}
	args, err := uiTestProcessArguments(raw)
	if err != nil {
		return uiTestProcess{}, err
	}
	after, err := p.uiTestProcessStart(ctx, carrier, pid)
	if err != nil || before != after {
		return uiTestProcess{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
	}
	return uiTestProcess{pid, before, hex.EncodeToString([]byte(strings.Join(args, "\x00") + "\x00"))}, nil
}
