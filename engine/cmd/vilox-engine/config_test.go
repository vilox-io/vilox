package main

import (
	"path/filepath"
	"strings"
	"testing"
)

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

func TestIOSProxyConfigurationRequiresOneExplicitPinnedComponent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-yet-deployed")
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{"path-only", []string{"--ios-proxy-component", path}, "IOS_PROXY_COMPONENT_OPTIONS_REQUIRED_TOGETHER"},
		{"hash-only", []string{"--ios-proxy-component-sha256", digest}, "IOS_PROXY_COMPONENT_OPTIONS_REQUIRED_TOGETHER"},
		{"relative", []string{"--ios-proxy-component", "component", "--ios-proxy-component-sha256", digest}, "IOS_PROXY_COMPONENT_OPTIONS_INVALID"},
		{"short", []string{"--ios-proxy-component", path, "--ios-proxy-component-sha256", "ab"}, "IOS_PROXY_COMPONENT_OPTIONS_INVALID"},
		{"not-hex", []string{"--ios-proxy-component", path, "--ios-proxy-component-sha256", strings.Repeat("z", 64)}, "IOS_PROXY_COMPONENT_OPTIONS_INVALID"},
		{"uppercase", []string{"--ios-proxy-component", path, "--ios-proxy-component-sha256", strings.ToUpper(digest)}, "IOS_PROXY_COMPONENT_OPTIONS_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseConfig(tc.args); err == nil || err.Error() != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
	c, err := parseConfig([]string{"--ios-proxy-component", path, "--ios-proxy-component-sha256", digest})
	if err != nil || c.iosProxyComponent != path || c.iosProxyComponentSHA256 != digest {
		t.Fatal(c, err)
	}
}
