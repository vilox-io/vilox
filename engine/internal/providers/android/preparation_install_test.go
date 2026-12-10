package android

import "testing"

func TestAndroidSignatureConflict(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{name: "update incompatible", output: "Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Package dev.vilox.mobile signatures do not match previously installed version]", want: true},
		{name: "inconsistent certificates", output: "Failure [INSTALL_PARSE_FAILED_INCONSISTENT_CERTIFICATES]", want: true},
		{name: "signature text", output: "signatures do not match previously installed version", want: true},
		{name: "version downgrade", output: "Failure [INSTALL_FAILED_VERSION_DOWNGRADE]", want: false},
		{name: "authorization", output: "Failure [INSTALL_FAILED_ABORTED: User rejected permissions]", want: false},
		{name: "empty", output: "", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := androidSignatureConflict(test.output); got != test.want {
				t.Fatalf("androidSignatureConflict(%q) = %v, want %v", test.output, got, test.want)
			}
		})
	}
}
