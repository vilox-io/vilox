package devicestream

import (
	"strings"
	"testing"
)

func TestMJPEGReader(t *testing.T) {
	body := "--vilox\r\nContent-Type: image/jpeg\r\nContent-Length: 3\r\n\r\nabc\r\n--vilox--\r\n"
	reader := NewMJPEGReader(strings.NewReader(body), "vilox")
	frame, err := reader.Next()
	if err != nil || string(frame) != "abc" {
		t.Fatalf("Next() = %q, %v", frame, err)
	}
}
