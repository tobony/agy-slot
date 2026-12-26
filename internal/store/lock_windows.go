//go:build windows

package store

import (
	"os"
	"syscall"
	"unsafe"
)

type Lock struct {
	f *os.File
}

var (
	modkernel32      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = modkernel32.NewProc("LockFileEx")
	procUnlockFileEx = modkernel32.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errorLockViolation      = syscall.Errno(33)
	errorIOPending          = syscall.Errno(997)
)

// tryLock takes an exclusive byte-range lock with LockFileEx. Unlike the
// previous O_EXCL lock file, the kernel releases it when the process dies, so
// a crash cannot leave a stale lock behind.
func tryLock(f *os.File) (bool, error) {
	ol := new(syscall.Overlapped)
	r1, _, e1 := procLockFileEx.Call(
		f.Fd(),
		uintptr(lockfileExclusiveLock|lockfileFailImmediately),
		0,
		1, 0,
		uintptr(unsafe.Pointer(ol)),
	)
	if r1 != 0 {
		return true, nil
	}
	if errno, ok := e1.(syscall.Errno); ok && (errno == errorLockViolation || errno == errorIOPending) {
		return false, nil
	}
	return false, e1
}

func unlock(f *os.File) {
	ol := new(syscall.Overlapped)
	_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(ol)))
}

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}
