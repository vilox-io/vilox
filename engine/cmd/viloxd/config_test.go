package main

import "testing"

func TestInvalidTransportConfigurationFailsBeforeStatePreparation(t *testing.T) {
	for _, args := range [][]string{
		{"--web-listen", "127.0.0.1:0"},
		{"--web-assets", t.TempDir()},
		{"--web-listen", "0.0.0.0:5123", "--web-assets", t.TempDir()},
		{"--ready-socket", "relative.sock"},
		{"unexpected"},
	} {
		if _, err := parseConfig(args); err == nil {
			t.Fatal("invalid daemon configuration accepted", args)
		}
	}
}
