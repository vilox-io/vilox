package android

import (
	"errors"
	"strings"
)

func sourceProcessBirth(raw []byte, pid string) (string, error) {
	line := strings.TrimSpace(string(raw))
	end := strings.LastIndex(line, ") ")
	if !strings.HasPrefix(line, pid+" (") || end < 0 {
		return "", errors.New("invalid Android process start time")
	}
	fields := strings.Fields(line[end+2:])
	if len(fields) < 20 || !canonicalDecimal(fields[19], 64, true) {
		return "", errors.New("invalid Android process start time")
	}
	return fields[19], nil
}
