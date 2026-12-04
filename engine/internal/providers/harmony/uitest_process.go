package harmony

import (
	"errors"
	"strconv"
	"strings"
)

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
