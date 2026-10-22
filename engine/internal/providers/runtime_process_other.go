//go:build !darwin || !cgo

package providers

import "errors"

func ReadRuntimeProcess(int) (RuntimeProcessIdentity, bool, error) {
	return RuntimeProcessIdentity{}, false, errors.New("RUNTIME_PROCESS_IDENTITY_REQUIRES_DARWIN_LIBPROC")
}
func ReadHostRuntimeBoot() (string, error) {
	return "", errors.New("HOST_BOOT_IDENTITY_REQUIRES_DARWIN_LIBPROC")
}
