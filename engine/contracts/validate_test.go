package contracts

import "testing"

func TestValidateDeviceOperation(t *testing.T) {
	if err := Validate("device:probeNetwork", map[string]any{"url": "http://vilox.ca/"}); err != nil {
		t.Fatalf("validate probeNetwork params: %v", err)
	}
	if err := Validate("device:probeNetwork", map[string]any{"url": "ftp://vilox.ca/"}); err == nil {
		t.Fatal("expected probeNetwork URL scheme rejection")
	}
	if err := Validate("input:probeNetwork", map[string]any{"url": "http://vilox.ca/"}); err == nil {
		t.Fatal("probeNetwork must stay outside the public input-operation union")
	}
}
