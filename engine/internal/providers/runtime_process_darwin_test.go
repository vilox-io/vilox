//go:build darwin && cgo

package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeRecoveryPublicProcessIdentityReadsWithoutDeviceMutation(t *testing.T) {
	first, exists, e := ReadRuntimeProcess(os.Getpid())
	if e != nil || !exists || first.PID != os.Getpid() || first.UID != os.Getuid() || first.Seconds == 0 || first.Microseconds >= 1000000 || !filepath.IsAbs(first.Executable) {
		t.Fatal(first, exists, e)
	}
	second, exists, e := ReadRuntimeProcess(os.Getpid())
	if e != nil || !exists || second != first {
		t.Fatal("process birth not stable", first, second, e)
	}
	if _, exists, e = ReadRuntimeProcess(2147483647); e != nil || exists {
		t.Fatal("nonexistent PID not distinguished from unknown", exists, e)
	}
	boot, e := ReadHostRuntimeBoot()
	if e != nil || len(boot) != 36 {
		t.Fatal("host boot disambiguator unavailable", boot, e)
	}
}
