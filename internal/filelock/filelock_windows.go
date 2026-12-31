//go:build windows

// Synced from modules/modules/filelock/go; edit upstream and re-sync.

package filelock

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

func lockFileBlocking(file *os.File) error {
	return winLockFileEx(file, lockfileExclusiveLock)
}

func tryLockFileNonBlocking(file *os.File) error {
	return winLockFileEx(file, lockfileExclusiveLock|lockfileFailImmediately)
}

func winLockFileEx(file *os.File, flags uint32) error {
	var ol syscall.Overlapped
	r1, _, err := procLockFileEx.Call(
		file.Fd(),
		uintptr(flags),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		return err
	}
	return nil
}

func unlockFile(file *os.File) error {
	var ol syscall.Overlapped
	r1, _, err := procUnlockFileEx.Call(
		file.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		return err
	}
	return nil
}
