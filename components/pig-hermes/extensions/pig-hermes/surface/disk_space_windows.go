//go:build windows

package surface

import (
	"syscall"
	"unsafe"
)

var (
	modKernel32Disk         = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW = modKernel32Disk.NewProc("GetDiskFreeSpaceExW")
)

func volumeDiskSpace(dir string) (freeBytes, totalBytes uint64, ok bool) {
	ptr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, false
	}
	var freeAvail, total, totalFree uint64
	r1, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 {
		return 0, 0, false
	}
	return freeAvail, total, true
}
