package hostplugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"time"

	"xder-chat-bot/server/internal/plugin"
)

type timeSnapshot struct {
	LocalTime        string `json:"localTime"`
	UTCTime          string `json:"utcTime"`
	LocalDate        string `json:"localDate"`
	Weekday          string `json:"weekday"`
	ZoneName         string `json:"zoneName"`
	UTC              string `json:"utcOffset"`
	UTCOffsetSeconds int    `json:"utcOffsetSeconds"`
	UnixMilliseconds int64  `json:"unixMilliseconds"`
}

type hostStatusSnapshot struct {
	ObservedAt          string          `json:"observedAt"`
	Hostname            string          `json:"hostname,omitempty"`
	OS                  string          `json:"os"`
	Architecture        string          `json:"architecture"`
	LogicalCPUCount     int             `json:"logicalCpuCount"`
	CPUUsagePercent     *float64        `json:"cpuUsagePercent,omitempty"`
	CPUSampleWindowMs   int             `json:"cpuSampleWindowMs,omitempty"`
	LoadAverage1Min     *float64        `json:"loadAverage1Min,omitempty"`
	LoadAverage5Min     *float64        `json:"loadAverage5Min,omitempty"`
	LoadAverage15Min    *float64        `json:"loadAverage15Min,omitempty"`
	Memory              *memorySnapshot `json:"memory,omitempty"`
	HostUptimeSeconds   *uint64         `json:"hostUptimeSeconds,omitempty"`
	GoVersion           string          `json:"goVersion"`
	ServerPID           int             `json:"serverPid"`
	ServerUptimeSeconds int64           `json:"serverUptimeSeconds"`
}

func currentTimeSnapshot(now time.Time) timeSnapshot {
	zoneName, offset := now.Zone()
	return timeSnapshot{
		LocalTime:        now.Format(time.RFC3339),
		UTCTime:          now.UTC().Format(time.RFC3339),
		LocalDate:        now.Format("2006-01-02"),
		Weekday:          now.Weekday().String(),
		ZoneName:         zoneName,
		UTC:              now.Format("-07:00"),
		UTCOffsetSeconds: offset,
		UnixMilliseconds: now.UnixMilli(),
	}
}

func currentHostStatus(ctx context.Context, startedAt time.Time) hostStatusSnapshot {
	now := time.Now()
	hostname, _ := os.Hostname()
	metrics := collectPlatformMetrics(ctx)
	status := hostStatusSnapshot{
		ObservedAt:        now.Format(time.RFC3339),
		Hostname:          hostname,
		OS:                runtime.GOOS,
		Architecture:      runtime.GOARCH,
		LogicalCPUCount:   runtime.NumCPU(),
		CPUUsagePercent:   metrics.CPUUsagePercent,
		LoadAverage1Min:   metrics.LoadAverage1Min,
		LoadAverage5Min:   metrics.LoadAverage5Min,
		LoadAverage15Min:  metrics.LoadAverage15Min,
		Memory:            metrics.Memory,
		HostUptimeSeconds: metrics.UptimeSeconds,
		GoVersion:         runtime.Version(),
		ServerPID:         os.Getpid(),
	}
	if metrics.CPUUsagePercent != nil {
		status.CPUSampleWindowMs = int(cpuSampleWindow / time.Millisecond)
	}
	if !startedAt.IsZero() {
		seconds := int64(time.Since(startedAt).Seconds())
		if seconds > 0 {
			status.ServerUptimeSeconds = seconds
		}
	}
	return status
}

func requireEmptyArguments(raw json.RawMessage) error {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return errors.New("arguments must be an empty JSON object")
	}
	if len(args) != 0 {
		return errors.New("this tool takes no arguments")
	}
	return nil
}

func (p *Plugin) registerTools(c *plugin.Context) {
	timeSchema := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	c.AddTool(plugin.Tool{
		Name:        ToolGetTime,
		Title:       "当前时间",
		Description: "只读查询运行 XDerChatBot 的宿主机当前时间，返回带时区的本地时间、UTC、日期、星期、时区名称与偏移、Unix 毫秒时间戳。不接受参数，不执行命令。",
		InputSchema: timeSchema,
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return p.runQuery(ctx, ToolGetTime, func(context.Context) (any, error) {
				if err := requireEmptyArguments(raw); err != nil {
					return nil, err
				}
				return currentTimeSnapshot(time.Now()), nil
			})
		},
	})
	statusSchema := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	c.AddTool(plugin.Tool{
		Name:        ToolGetStatus,
		Title:       "宿主机状态",
		Description: "只读获取运行 XDerChatBot 的宿主机基础状态：主机名、操作系统与架构、逻辑 CPU 核数、约 200ms 采样的整机 CPU 使用率、可用时的 1/5/15 分钟平均负载、物理内存总量/可用/已用/百分比、系统与插件运行时长、服务 PID 和 Go 运行时版本。不返回用户名、环境变量、密钥、进程列表或文件内容；不接受参数。",
		InputSchema: statusSchema,
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return p.runQuery(ctx, ToolGetStatus, func(ctx context.Context) (any, error) {
				if err := requireEmptyArguments(raw); err != nil {
					return nil, err
				}
				p.mu.RLock()
				started := p.startedAt
				p.mu.RUnlock()
				return currentHostStatus(ctx, started), nil
			})
		},
	})
}
