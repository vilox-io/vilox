package devicestream

import "testing"

func TestParseLogLine(t *testing.T) {
	tests := []struct {
		platform string
		line     string
		want     LogLine
	}{
		{"android", "12-03 10:00:00.123  1234  1234 I ActivityManager: Start proc", LogLine{TS: "12-03 10:00:00.123", Level: "info", Tag: "ActivityManager", Message: "Start proc"}},
		{"harmony", "12-02 03:28:46.910 21188 21188 I A03d00/JSAPP: VILOX_ACT_TIMING", LogLine{TS: "12-02 03:28:46.910", Level: "info", Tag: "JSAPP", Message: "VILOX_ACT_TIMING"}},
		{"ios", "2026-12-03 10:00:00.123456-0800  SpringBoard[120:456] UIKit[Application] did finish launch", LogLine{TS: "2026-12-03 10:00:00.123456-0800", Level: "info", Tag: "SpringBoard", Message: "UIKit[Application] did finish launch"}},
	}
	for _, test := range tests {
		got, ok := ParseLogLine(test.platform, test.line)
		if !ok || got != test.want {
			t.Fatalf("%s parse = %#v, %v; want %#v", test.platform, got, ok, test.want)
		}
	}
}
