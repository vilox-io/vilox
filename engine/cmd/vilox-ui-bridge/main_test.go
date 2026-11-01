package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestBridgeReportsInvalidAndUnavailableSetupWithoutPanicking(t *testing.T) {
	for _, test := range []struct {
		args    []string
		code    int
		message string
	}{
		{[]string{"--listen", "0.0.0.0:0"}, 64, "loopback endpoint required"},
		{[]string{"--listen", "not-a-listen-address"}, 64, "loopback endpoint required"},
		{[]string{"extra"}, 64, ""},
		{[]string{"--state", t.TempDir()}, 69, "matching authenticated Engine required"},
	} {
		var output, errorsOutput bytes.Buffer
		if code := runBridge(context.Background(), test.args, &output, &errorsOutput); code != test.code || output.Len() != 0 || !strings.Contains(errorsOutput.String(), test.message) {
			t.Fatal(test.args, code, output.String(), errorsOutput.String())
		}
	}
}
