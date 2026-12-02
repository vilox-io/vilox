package main

import (
	"strings"
	"testing"
)

func TestCatalogMethodCoversMCPCLI(t *testing.T) {
	tests := []struct {
		cli    string
		method string
	}{
		{"screen open", "manual.open"},
		{"screen renew", "manual.renew"},
		{"screen close", "manual.close"},
		{"screen stop", "manual.stop"},
		{"screen observe", "manual.observe"},
		{"screen wait", "manual.wait"},
		{"screen act", "manual.action"},
		{"screen scroll", "manual.scroll"},
		{"screen collect", "manual.collect"},
		{"case list", "case.list"},
		{"case get", "case.get"},
		{"case save", "case.save"},
		{"case try", "case.tryDraft"},
		{"case plan", "case.planDraft"},
		{"case qualify", "case.qualify"},
		{"verify submit", "verification.submit"},
		{"verify status", "verification.status"},
		{"verify report", "verification.report"},
		{"test start", "run.start"},
		{"trace run", "run.trace"},
		{"trace evidence", "evidence.read"},
		{"trace report-open", "report.open"},
		{"trace report-renew", "report.renew"},
		{"trace report-close", "report.close"},
		{"trace export-read", "report.exportRead"},
		{"trace export-close", "report.exportClose"},
		{"config model-review", "model.review"},
		{"devices candidates", "device.candidates"},
		{"recording start", "recording.start"},
		{"recording status", "recording.status"},
		{"recording input", "recording.input"},
		{"recording stop", "recording.stop"},
	}

	for _, test := range tests {
		t.Run(test.cli, func(t *testing.T) {
			args := strings.Fields(test.cli)
			method, count := catalogMethod(args)
			if method != test.method {
				t.Fatalf("catalogMethod(%q) = %q, want %q", test.cli, method, test.method)
			}
			if count != len(args) {
				t.Fatalf("catalogMethod(%q) matched %d words, want %d", test.cli, count, len(args))
			}
		})
	}
}
