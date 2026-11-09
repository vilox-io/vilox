//go:build darwin && cgo

package iossimcapture

/*
#include <libproc.h>
#include <sys/proc_info.h>
*/
import "C"

import (
	"errors"
	"os"
	"unsafe"
)

// Enumerate the original child's UID, not a guessed PID. Buffer saturation or
// any unreadable live identity leaves producer absence unproved.
func controllerUIDProcesses() ([]int, error) {
	size := int(C.proc_listpids(C.PROC_UID_ONLY, C.uint32_t(os.Getuid()), nil, 0))
	if size <= 0 {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_ENUMERATION_UNCONFIRMED")
	}
	pids := make([]C.int, 2*(size/int(C.sizeof_int)+1))
	n := int(C.proc_listpids(C.PROC_UID_ONLY, C.uint32_t(os.Getuid()), unsafe.Pointer(&pids[0]), C.int(len(pids)*int(C.sizeof_int))))
	if n <= 0 || n >= len(pids)*int(C.sizeof_int) || n%int(C.sizeof_int) != 0 {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_ENUMERATION_UNCONFIRMED")
	}
	out := make([]int, 0, n/int(C.sizeof_int))
	for _, pid := range pids[:n/int(C.sizeof_int)] {
		if pid > 0 {
			out = append(out, int(pid))
		}
	}
	return out, nil
}
