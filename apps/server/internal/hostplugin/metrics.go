package hostplugin

import (
	"context"
	"math"
	"time"
)

const cpuSampleWindow = 200 * time.Millisecond

// memorySnapshot is a non-identifying summary of physical memory.
type memorySnapshot struct {
	TotalBytes     uint64  `json:"totalBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	UsedPercent    float64 `json:"usedPercent"`
}

// platformMetrics contains optional readings. A nil field means the platform
// could not provide a trustworthy value; callers must not invent one.
type platformMetrics struct {
	CPUUsagePercent  *float64
	LoadAverage1Min  *float64
	LoadAverage5Min  *float64
	LoadAverage15Min *float64
	Memory           *memorySnapshot
	UptimeSeconds    *uint64
}

func roundPercent(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	if value < 0 {
		value = 0
	}
	if value > 100 {
		value = 100
	}
	return math.Round(value*10) / 10
}

func waitForCPUSample(ctx context.Context) bool {
	timer := time.NewTimer(cpuSampleWindow)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
