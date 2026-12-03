package harmony

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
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
			return nil, errors.New("HARMONY_UITEST_PROCESS_IDENTITY_INVALID")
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
