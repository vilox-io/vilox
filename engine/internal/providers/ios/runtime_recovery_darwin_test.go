//go:build darwin && cgo

package ios

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeRecoveryPublicProcessIdentityReadsWithoutDeviceMutation(t *testing.T) {
	first, exists, e := readRuntimeProcess(os.Getpid())
	if e != nil || !exists || first.PID != os.Getpid() || first.Seconds == 0 || first.Microseconds >= 1000000 || !filepath.IsAbs(first.Executable) {
		t.Fatal(first, exists, e)
	}
	second, exists, e := readRuntimeProcess(os.Getpid())
	if e != nil || !exists || second != first {
		t.Fatal("process birth not stable", first, second, e)
	}
	if _, exists, e = readRuntimeProcess(2147483647); e != nil || exists {
		t.Fatal("nonexistent PID not distinguished from unknown", exists, e)
	}
	boot, e := readHostRuntimeBoot()
	if e != nil || len(boot) != 36 {
		t.Fatal("host boot disambiguator unavailable", boot, e)
	}
}
