//go:build windows

package hostplugin

import (
	"context"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	hostKernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	hostProcGetSystemTimes       = hostKernel32.NewProc("GetSystemTimes")
	hostProcGlobalMemoryStatusEx = hostKernel32.NewProc("GlobalMemoryStatusEx")
)

type hostFileTime struct {
	LowDateTime  uint32
	HighDateTime uint32
}

type hostMemoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func fileTimeValue(value hostFileTime) uint64 {
	return uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
}

// readSystemTimes returns cumulative 100-nanosecond counts. Kernel time
// includes idle time, so busy = (kernel + user) - idle.
func readSystemTimes() (idle, kernel, user uint64, err error) {
	var idleTime, kernelTime, userTime hostFileTime
	result, _, _ := hostProcGetSystemTimes.Call(uintptr(unsafe.Pointer(&idleTime)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&userTime)))
	if result == 0 {
		return 0, 0, 0, errors.New("GetSystemTimes failed")
	}
	return fileTimeValue(idleTime), fileTimeValue(kernelTime), fileTimeValue(userTime), nil
}

func readWindowsCPUUsage(ctx context.Context) *float64 {
	idleA, kernelA, userA, err := readSystemTimes()
	if err != nil || !waitForCPUSample(ctx) {
		return nil
	}
	idleB, kernelB, userB, err := readSystemTimes()
	if err != nil || kernelB < kernelA || userB < userA || idleB < idleA {
		return nil
	}
	total := (kernelB - kernelA) + (userB - userA)
	idle := idleB - idleA
	if total == 0 || idle > total {
		return nil
	}
	value := roundPercent(float64(total-idle) / float64(total) * 100)
	return &value
}

func readWindowsMemory() *memorySnapshot {
	var status hostMemoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	result, _, _ := hostProcGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if result == 0 || status.TotalPhys == 0 || status.AvailPhys > status.TotalPhys {
		return nil
	}
	used := status.TotalPhys - status.AvailPhys
	return &memorySnapshot{TotalBytes: status.TotalPhys, AvailableBytes: status.AvailPhys, UsedBytes: used, UsedPercent: roundPercent(float64(used) / float64(status.TotalPhys) * 100)}
}

func collectPlatformMetrics(ctx context.Context) platformMetrics {
	metrics := platformMetrics{CPUUsagePercent: readWindowsCPUUsage(ctx), Memory: readWindowsMemory()}
	uptime := uint64(windows.DurationSinceBoot().Seconds())
	metrics.UptimeSeconds = &uptime
	return metrics
}
