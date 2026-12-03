//go:build darwin && cgo

package providers

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/sysctl.h>
#include <errno.h>
#include <string.h>
static int vilox_runtime_process(int pid, struct proc_bsdinfo *info, char *path, int pathsize) {
 errno=0;
 int n=proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, info, sizeof(*info));
 if(n==0 && errno==ESRCH) return 0;
 if(n!=sizeof(*info)) return -1;
 if(proc_pidpath(pid,path,pathsize)<=0) return -1;
 return 1;
}
static int vilox_host_boot(char *value, size_t size) {
 return sysctlbyname("kern.bootsessionuuid",value,&size,NULL,0);
}
*/
import "C"
import (
	"errors"
	"strings"
	"unsafe"
)

func ReadRuntimeProcess(pid int) (RuntimeProcessIdentity, bool, error) {
	var info C.struct_proc_bsdinfo
	var path [4096]C.char
	switch C.vilox_runtime_process(C.int(pid), &info, &path[0], C.int(len(path))) {
	case 0:
		return RuntimeProcessIdentity{}, false, nil
	case 1:
		if int(info.pbi_pid) != pid {
			return RuntimeProcessIdentity{}, false, errors.New("libproc returned a different process")
		}
		return RuntimeProcessIdentity{PID: pid, UID: int(info.pbi_uid), Seconds: uint64(info.pbi_start_tvsec), Microseconds: uint64(info.pbi_start_tvusec), Executable: C.GoString(&path[0])}, true, nil
	default:
		return RuntimeProcessIdentity{}, false, errors.New("libproc returned no process identity")
	}
}
func ReadHostRuntimeBoot() (string, error) {
	var value [128]byte
	if C.vilox_host_boot((*C.char)(unsafe.Pointer(&value[0])), C.size_t(len(value))) != 0 {
		return "", errors.New("host boot identity unavailable")
	}
	return strings.TrimRight(string(value[:]), "\x00"), nil
}
