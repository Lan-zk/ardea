//go:build windows

package plugins

import (
	"encoding/hex"
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func tryFileLease(f *os.File, exclusive bool) error {
	const (
		failImmediately = 1
		exclusiveLock   = 2
		lockViolation   = syscall.Errno(33)
	)
	flags := uintptr(failImmediately)
	if exclusive {
		flags |= exclusiveLock
	}
	var ol syscall.Overlapped
	ok, _, err := lockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if ok != 0 {
		return nil
	}
	if errors.Is(err, lockViolation) {
		return ErrLeaseBusy
	}
	return err
}

func processGone(pid int) bool {
	p, err := os.FindProcess(pid)
	if err == nil {
		_ = p.Release()
	}
	// OpenProcess returns ERROR_INVALID_PARAMETER for a nonexistent PID.
	return errors.Is(err, syscall.Errno(87))
}

var querySystemInformation = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQuerySystemInformation")

func bootID() string {
	// SYSTEM_BOOT_ENVIRONMENT_INFORMATION starts with the boot session GUID.
	const systemBootEnvironmentInformation = 90
	var info struct {
		GUID         [16]byte
		FirmwareType uint32
		_            uint32
		BootFlags    uint64
	}
	if querySystemInformation.Find() != nil {
		return ""
	}
	var n uint32
	status, _, _ := querySystemInformation.Call(systemBootEnvironmentInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), uintptr(unsafe.Pointer(&n)))
	if status != 0 || n < 16 || info.GUID == [16]byte{} {
		return ""
	}
	return hex.EncodeToString(info.GUID[:])
}
