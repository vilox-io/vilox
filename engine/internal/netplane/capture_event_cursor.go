package netplane

import (
	"errors"
	"strconv"
)

func captureSequence(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != value {
		return 0, errors.New("CAPTURE_EVENT_CURSOR_INVALID")
	}
	return n, nil
}
