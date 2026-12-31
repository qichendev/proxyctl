//go:build windows

package manager

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32Lock   = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx = kernel32Lock.NewProc("LockFileEx")
	procUnlockEx   = kernel32Lock.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
)

func Lock() (func(), error) {
	if !CanManage() {
		return nil, errors.New("cannot access proxyctl configuration directory")
	}
	path := LockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	var ol syscall.Overlapped
	r1, _, _ := procLockFileEx.Call(
		uintptr(f.Fd()),
		uintptr(lockfileExclusiveLock|lockfileFailImmediately),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		f.Close()
		return nil, errors.New("another proxyctl operation is running")
	}
	return func() {
		var uol syscall.Overlapped
		_, _, _ = procUnlockEx.Call(uintptr(f.Fd()), 0, 1, 0, uintptr(unsafe.Pointer(&uol)))
		_ = f.Close()
	}, nil
}
