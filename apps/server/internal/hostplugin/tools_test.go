package hostplugin

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"
	"time"
)

func TestRequireEmptyArguments(t *testing.T) {
	for _, valid := range []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(" { } ")} {
		if err := requireEmptyArguments(valid); err != nil {
			t.Fatalf("valid empty arguments %q rejected: %v", valid, err)
		}
	}
	for _, invalid := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`[]`), json.RawMessage(`{"command":"whoami"}`), json.RawMessage(`{"x":1}`)} {
		if err := requireEmptyArguments(invalid); err == nil {
			t.Fatalf("invalid arguments %q accepted", invalid)
		}
	}
}

func TestCurrentTimeSnapshotIncludesZonedAndUTCFields(t *testing.T) {
	now := time.Date(2026, 12, 25, 5, 1, 2, 0, time.FixedZone("CST", 8*3600))
	snapshot := currentTimeSnapshot(now)
	if snapshot.LocalTime != "2026-12-25T05:01:02+08:00" || snapshot.UTCTime != "2026-12-24T21:01:02Z" {
		t.Fatalf("unexpected times: %+v", snapshot)
	}
	if snapshot.LocalDate != "2026-12-25" || snapshot.ZoneName != "CST" || snapshot.UTCOffsetSeconds != 8*3600 || snapshot.UnixMilliseconds != now.UnixMilli() {
		t.Fatalf("unexpected metadata: %+v", snapshot)
	}
}

func TestCurrentHostStatusNeverNeedsArgumentsOrUserData(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status := currentHostStatus(ctx, time.Now().Add(-3*time.Second))
	if status.OS != runtime.GOOS || status.Architecture != runtime.GOARCH || status.LogicalCPUCount != runtime.NumCPU() || status.ObservedAt == "" {
		t.Fatalf("portable host fields missing: %+v", status)
	}
	if status.ServerPID <= 0 || status.GoVersion == "" {
		t.Fatalf("server metadata missing: %+v", status)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		if status.Memory == nil || status.Memory.TotalBytes == 0 || status.Memory.UsedBytes+status.Memory.AvailableBytes != status.Memory.TotalBytes {
			t.Fatalf("memory snapshot inconsistent: %+v", status.Memory)
		}
		if status.HostUptimeSeconds == nil || status.CPUUsagePercent == nil {
			t.Fatalf("platform metrics missing: %+v", status)
		}
	}
}
