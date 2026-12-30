//go:build windows

package hubstore

import (
	"syscall"
	"time"
	"unsafe"
)

const (
	movefileReplaceExisting = 0x1
	movefileWriteThrough    = 0x8

	errAccessDenied     = syscall.Errno(5)
	errSharingViolation = syscall.Errno(32)
	errLockViolation    = syscall.Errno(33)
)

var (
	kernel32DLL   = syscall.NewLazyDLL("kernel32.dll")
	procMoveFileW = kernel32DLL.NewProc("MoveFileExW")
)

func replaceFile(tmp, destPath string) error {
	from, err := syscall.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(destPath)
	if err != nil {
		return err
	}
	const flags = uintptr(movefileReplaceExisting | movefileWriteThrough)
	var lastErr error
	for attempt := range 8 {
		r1, _, e1 := procMoveFileW.Call(
			uintptr(unsafe.Pointer(from)),
			uintptr(unsafe.Pointer(to)),
			flags,
		)
		if r1 != 0 {
			return nil
		}
		if errno, ok := e1.(syscall.Errno); ok && errno == 0 {
			lastErr = syscall.EINVAL
		} else {
			lastErr = e1
		}
		if e1 != errSharingViolation && e1 != errLockViolation && e1 != errAccessDenied {
			return lastErr
		}
		if attempt < 7 {
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
	}
	return lastErr
}
