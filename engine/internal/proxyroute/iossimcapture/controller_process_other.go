//go:build !darwin || !cgo

package iossimcapture

import "errors"

func controllerUIDProcesses() ([]int, error) {
	return nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_ENUMERATION_REQUIRES_DARWIN_LIBPROC")
}

func observeControllerProcess(int, [][16]byte) (string, *ControllerExecutableExclusion, error) {
	return "", nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_ENUMERATION_REQUIRES_DARWIN_LIBPROC")
}
