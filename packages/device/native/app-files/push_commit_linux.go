package main

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

func commitNewFile(parent *os.Root, directory *os.File, temporary, target string) error {
	// Both names are validated single components relative to an admitted
	// directory descriptor. RENAME_NOREPLACE=1 is the Linux kernel ABI.
	from, err := syscall.BytePtrFromString(temporary)
	if err != nil {
		return err
	}
	to, err := syscall.BytePtrFromString(target)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(renameat2Trap, directory.Fd(), uintptr(unsafe.Pointer(from)), directory.Fd(), uintptr(unsafe.Pointer(to)), 1, 0)
	runtime.KeepAlive(directory)
	runtime.KeepAlive(from)
	runtime.KeepAlive(to)
	if errno != 0 {
		return errno
	}
	return nil
}
