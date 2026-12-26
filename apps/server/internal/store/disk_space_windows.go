//go:build windows

package store

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceExProc = kernel32DLL.NewProc("GetDiskFreeSpaceExW")
)

// availableDiskBytes calls GetDiskFreeSpaceExW for the free bytes available to
// the calling user on the backup destination directory.
func availableDiskBytes(dir string) (uint64, error) {
	if absolute, err := filepath.Abs(dir); err == nil {
		dir = absolute
	}
	pathPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var availableBytes, totalBytes, totalFreeBytes uint64
	result, _, callErr := getDiskFreeSpaceExProc.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(unsafe.Pointer(&availableBytes)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)
	if result == 0 {
		if callErr != nil {
			return 0, fmt.Errorf("GetDiskFreeSpaceExW(%q): %w", dir, callErr)
		}
		return 0, fmt.Errorf("GetDiskFreeSpaceExW(%q) failed", dir)
	}
	return availableBytes, nil
}
