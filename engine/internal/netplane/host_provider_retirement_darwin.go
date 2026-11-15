//go:build darwin && cgo

package netplane

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <errno.h>
// ESRCH requires one final absence observation, never a retry of the path read.
static int capture_provider_read_failed(int pid) {
 int read_errno = errno;
 if (read_errno != ESRCH) return -1;
 struct proc_bsdshortinfo final;
 errno = 0;
 int n = proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 0, &final, sizeof(final));
 if (n == 0 && errno == ESRCH) return 0;
 if (errno == 0) errno = read_errno;
 return -1;
}
static int capture_provider_process(int pid, struct proc_bsdshortinfo *before,
 struct proc_bsdshortinfo *after, char *first, char *last, int pathsize) {
 errno = 0;
 int n = proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 0, before, sizeof(*before));
 if (n != sizeof(*before)) return capture_provider_read_failed(pid);
 errno = 0;
 if (proc_pidpath(pid, first, pathsize) <= 0) return capture_provider_read_failed(pid);
 errno = 0;
 if (proc_pidpath(pid, last, pathsize) <= 0) return capture_provider_read_failed(pid);
 errno = 0;
 if (proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 0, after, sizeof(*after)) != sizeof(*after)) return capture_provider_read_failed(pid);
 return 1;
}
*/
import "C"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

// Absence is executable-wide, across every UID. A Provider may run as a system
// service; the GUI user's process list cannot prove that source has exited.
func observeHostProviderAbsent(ctx context.Context, component iossimcapture.Component, expectedBoot string) (hostProviderAbsence, error) {
	var proof hostProviderAbsence
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return proof, err
	}
	if boot != expectedBoot || boot == "" {
		return proof, errors.New("HOST_CAPTURE_HOST_BOOT_CHANGED")
	}
	bundle := filepath.Join(component.App, "Contents/Library/SystemExtensions", iossimcapture.ProviderID+".systemextension")
	if err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", bundle).Run(); err != nil {
		return proof, err
	}
	raw, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(bundle, "Contents/Info.plist")).Output()
	if err != nil {
		return proof, err
	}
	if string(bytes.TrimSpace(raw)) != iossimcapture.ProviderID {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_IMAGE_CHANGED")
	}
	raw, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "ViloxBuildIdentity", "raw", "-o", "-", filepath.Join(bundle, "Contents/Info.plist")).Output()
	if err != nil {
		return proof, err
	}
	if string(bytes.TrimSpace(raw)) != component.Identity {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_BUILD_CHANGED")
	}
	raw, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", filepath.Join(bundle, "Contents/Info.plist")).Output()
	if err != nil {
		return proof, err
	}
	name := string(bytes.TrimSpace(raw))
	if name == "" || filepath.Base(name) != name {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_EXECUTABLE_INVALID")
	}
	executable := filepath.Join(bundle, "Contents/MacOS", name)
	image, err := os.ReadFile(executable)
	if err != nil {
		return proof, err
	}
	hash := sha256.Sum256(image)
	proof = hostProviderAbsence{HostBoot: boot, BuildIdentity: component.Identity, Executable: executable, ExecutableSHA256: hex.EncodeToString(hash[:]), StartedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	size := int(C.proc_listpids(C.PROC_ALL_PIDS, 0, nil, 0))
	if size <= 0 {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_PROCESS_ENUMERATION_UNCONFIRMED")
	}
	pids := make([]C.int, 2*(size/int(C.sizeof_int)+1))
	count := int(C.proc_listpids(C.PROC_ALL_PIDS, 0, unsafe.Pointer(&pids[0]), C.int(len(pids)*int(C.sizeof_int))))
	if count <= 0 || count >= len(pids)*int(C.sizeof_int) || count%int(C.sizeof_int) != 0 {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_PROCESS_ENUMERATION_UNCONFIRMED")
	}
	for _, rawPID := range pids[:count/int(C.sizeof_int)] {
		if rawPID <= 0 {
			continue
		}
		if err = ctx.Err(); err != nil {
			return proof, err
		}
		pid := int(rawPID)
		var before, after C.struct_proc_bsdshortinfo
		var first, last [C.PROC_PIDPATHINFO_MAXSIZE]C.char
		result, callErr := C.capture_provider_process(rawPID, &before, &after, &first[0], &last[0], C.int(len(first)))
		if result == 0 {
			proof.VanishedPIDs = append(proof.VanishedPIDs, pid)
			continue
		}
		if result < 0 {
			return proof, fmt.Errorf("HOST_CAPTURE_PROVIDER_PROCESS_UNCONFIRMED: pid=%d: %v", pid, callErr)
		}
		if int(before.pbsi_pid) != pid || before.pbsi_pid != after.pbsi_pid || before.pbsi_uid != after.pbsi_uid {
			return proof, errors.New("HOST_CAPTURE_PROVIDER_PROCESS_IDENTITY_CHANGED")
		}
		processPath := C.GoString(&first[0])
		if processPath != C.GoString(&last[0]) {
			return proof, errors.New("HOST_CAPTURE_PROVIDER_PROCESS_EXECUTABLE_CHANGED")
		}
		// These are bounded non-Provider path observations, not original producer
		// birth identities. SHORTBSDINFO does not require the caller's UID;
		// full BSD birth data does. The original writer proof is independent.
		if filepath.Base(processPath) == name || strings.Contains(processPath, "/"+iossimcapture.ProviderID+".systemextension/") {
			return proof, fmt.Errorf("HOST_CAPTURE_PROVIDER_PROCESS_STILL_ACTIVE: pid=%d", pid)
		}
		pathHash := sha256.Sum256([]byte(processPath))
		proof.Processes = append(proof.Processes, hostProviderProcessExclusion{PID: pid, UID: int(before.pbsi_uid), ExecutablePathSHA256: hex.EncodeToString(pathHash[:])})
	}
	afterImage, err := os.ReadFile(executable)
	if err != nil {
		return proof, err
	}
	afterHash := sha256.Sum256(afterImage)
	if afterHash != hash {
		return proof, errors.New("HOST_CAPTURE_PROVIDER_IMAGE_CHANGED")
	}
	boot, err = providers.ReadHostRuntimeBoot()
	if err != nil {
		return proof, err
	}
	if boot != expectedBoot {
		return proof, errors.New("HOST_CAPTURE_HOST_BOOT_CHANGED")
	}
	proof.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return proof, nil
}
