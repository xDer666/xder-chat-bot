//go:build !windows && !linux

package hostplugin

import "context"

// Other targets currently expose only portable configuration fields. CPU
// usage, load average, memory and uptime stay absent rather than being faked.
func collectPlatformMetrics(context.Context) platformMetrics { return platformMetrics{} }
