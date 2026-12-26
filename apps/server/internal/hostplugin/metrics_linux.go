//go:build linux

package hostplugin

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
)

func readLinuxMemory() *memorySnapshot {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil
	}
	values := map[string]uint64{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		number, parseErr := strconv.ParseUint(fields[1], 10, 64)
		if parseErr == nil {
			values[key] = number * 1024
		}
	}
	total := values["MemTotal"]
	available, ok := values["MemAvailable"]
	if !ok {
		available = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	if total == 0 || available > total {
		return nil
	}
	used := total - available
	return &memorySnapshot{TotalBytes: total, AvailableBytes: available, UsedBytes: used, UsedPercent: roundPercent(float64(used) / float64(total) * 100)}
}

func readLinuxCPUTimes() (total, idle uint64, err error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	line := strings.SplitN(string(raw), "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, errors.New("unexpected /proc/stat format")
	}
	values := make([]uint64, 0, len(fields)-1)
	for _, field := range fields[1:] {
		value, parseErr := strconv.ParseUint(field, 10, 64)
		if parseErr != nil {
			return 0, 0, parseErr
		}
		values = append(values, value)
	}
	// user, nice, system, idle, iowait, irq, softirq, steal. guest values
	// are already included in user/nice and must not be counted twice.
	count := len(values)
	if count > 8 {
		count = 8
	}
	for index := 0; index < count; index++ {
		total += values[index]
	}
	idle = values[3]
	if count > 4 {
		idle += values[4]
	}
	return total, idle, nil
}

func readLinuxCPUUsage(ctx context.Context) *float64 {
	totalA, idleA, err := readLinuxCPUTimes()
	if err != nil || !waitForCPUSample(ctx) {
		return nil
	}
	totalB, idleB, err := readLinuxCPUTimes()
	if err != nil || totalB <= totalA || idleB < idleA {
		return nil
	}
	total := totalB - totalA
	idle := idleB - idleA
	if idle > total {
		return nil
	}
	value := roundPercent(float64(total-idle) / float64(total) * 100)
	return &value
}

func readLinuxLoadAverage() (one, five, fifteen *float64) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil, nil, nil
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 3 {
		return nil, nil, nil
	}
	values := make([]float64, 3)
	for index := 0; index < 3; index++ {
		value, parseErr := strconv.ParseFloat(fields[index], 64)
		if parseErr != nil {
			return nil, nil, nil
		}
		values[index] = value
	}
	return &values[0], &values[1], &values[2]
}

func readLinuxUptime() *uint64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return nil
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || value < 0 {
		return nil
	}
	uptime := uint64(value)
	return &uptime
}

func collectPlatformMetrics(ctx context.Context) platformMetrics {
	one, five, fifteen := readLinuxLoadAverage()
	return platformMetrics{CPUUsagePercent: readLinuxCPUUsage(ctx), LoadAverage1Min: one, LoadAverage5Min: five, LoadAverage15Min: fifteen, Memory: readLinuxMemory(), UptimeSeconds: readLinuxUptime()}
}
