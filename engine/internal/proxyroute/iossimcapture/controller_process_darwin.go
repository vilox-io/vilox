//go:build darwin && cgo

package iossimcapture

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <errno.h>

static int controller_bsd(int pid, struct proc_bsdinfo *info) {
 errno = 0;
 int n = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, info, sizeof(*info));
 if (n == 0 && errno == ESRCH) return 0;
 if (n != sizeof(*info)) return -1;
 return 1;
}

// 0: vanished; 1: readable path; 2: ENOENT with bracketed kernel UUID.
// No failed path lookup other than ENOENT admits the UUID exclusion proof.
static int controller_observe(int pid, struct proc_bsdinfo *before,
 struct proc_bsdinfo *after, char *path, int pathsize,
 struct rusage_info_v0 *first, struct rusage_info_v0 *last, int *stage) {
 *stage = 1;
 int result = controller_bsd(pid, before);
 if (result != 1) return result;
 *stage = 2;
 errno = 0;
 int path_result = proc_pidpath(pid, path, pathsize);
 if (path_result <= 0 && errno != ENOENT) return -1;
 if (path_result <= 0) {
  *stage = 3;
  if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)first) != 0) return -1;
  *stage = 4;
  if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)last) != 0) return -1;
 }
 *stage = 5;
 // Once observation has begun, even ESRCH leaves this observation unproved.
 if (controller_bsd(pid, after) != 1) return -1;
 return path_result > 0 ? 1 : 2;
}
*/
import "C"

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"syscall"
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

func observeControllerProcess(pid int, executableUUIDs [][16]byte) (string, *ControllerExecutableExclusion, error) {
	var before, after C.struct_proc_bsdinfo
	var first, last C.struct_rusage_info_v0
	var path [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	var stage C.int
	result, callErr := C.controller_observe(C.int(pid), &before, &after, &path[0], C.int(len(path)), &first, &last, &stage)
	if result == 0 {
		return "", nil, nil
	}
	if result < 0 {
		if callErr == nil {
			callErr = syscall.EIO
		}
		return "", nil, fmt.Errorf("IOS_SIMULATOR_CAPTURE_PROCESS_IDENTITY_UNCONFIRMED: pid=%d stage=%d: %w", pid, int(stage), callErr)
	}
	if int(before.pbi_pid) != pid || before.pbi_pid != after.pbi_pid || before.pbi_uid != after.pbi_uid ||
		int(before.pbi_uid) != os.Getuid() || before.pbi_start_tvsec != after.pbi_start_tvsec || before.pbi_start_tvusec != after.pbi_start_tvusec {
		return "", nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_IDENTITY_CHANGED")
	}
	if result == 1 {
		return C.GoString(&path[0]), nil, nil
	}
	var uuid, finalUUID [16]byte
	for i := range uuid {
		uuid[i], finalUUID[i] = byte(first.ri_uuid[i]), byte(last.ri_uuid[i])
	}
	if uuid == [16]byte{} || uuid != finalUUID || first.ri_proc_start_abstime == 0 ||
		first.ri_proc_start_abstime != last.ri_proc_start_abstime || first.ri_proc_exit_abstime != 0 || last.ri_proc_exit_abstime != 0 {
		return "", nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_EXECUTABLE_UUID_UNCONFIRMED")
	}
	if len(executableUUIDs) == 0 {
		return "", nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
	}
	for _, expected := range executableUUIDs {
		// Equality is only a possible producer, never a complete signed identity.
		if uuid == expected {
			return "", nil, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_EXECUTABLE_UUID_NOT_EXCLUDED")
		}
	}
	return "", &ControllerExecutableExclusion{
		PID: pid, UID: int(before.pbi_uid), StartSeconds: uint64(before.pbi_start_tvsec), StartMicroseconds: uint64(before.pbi_start_tvusec),
		StartAbsolute: uint64(first.ri_proc_start_abstime), ExecutableUUID: hex.EncodeToString(uuid[:]), PathErrno: int(syscall.ENOENT),
	}, nil
}
