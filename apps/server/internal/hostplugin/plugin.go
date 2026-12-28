// Package hostplugin is the official read-only host information plugin. It
// keeps the legacy "terminal" binding ID so existing characters retain their
// explicit installation while losing every arbitrary-command capability.
package hostplugin

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"xder-chat-bot/server/internal/plugin"
)

const (
	// ID stays "terminal" only for compatibility with existing character
	// bindings. The public name and exposed tools describe a read-only host
	// information plugin, never a shell.
	ID            = "terminal"
	Version       = "2.0.0"
	ToolGetTime   = "host_get_time"
	ToolGetStatus = "host_get_status"
)

type Options struct {
	CharacterID string
	Config      Config
	Logger      *plugin.Logger
}

func Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:             ID,
		Name:           "宿主状态与时间",
		Version:        Version,
		Description:    "官方只读宿主工具：提供运行 XDerChatBot 的电脑当前时间、系统配置、内存、CPU 负载和运行时长；不接受 shell 命令，不读写文件。",
		Capabilities:   []string{"tools", "prompt", "config", "logs", "metrics"},
		DefaultEnabled: true,
	}
}

func Definition(options Options) plugin.Definition {
	return plugin.Definition{Manifest: Manifest(), Factory: func() plugin.Instance { return &Plugin{options: options} }}
}

type Plugin struct {
	options        Options
	mu             sync.RWMutex
	active         bool
	logger         *plugin.Logger
	startedAt      time.Time
	totalCalls     atomic.Int64
	failedCalls    atomic.Int64
	lastDurationMs atomic.Int64
}

func (p *Plugin) Start(c *plugin.Context) error {
	if c == nil {
		return errors.New("host tools require a plugin context")
	}
	cfg := p.options.Config
	if cfg.LogLevel == "" {
		cfg = DefaultConfig()
	}
	logger := p.options.Logger
	if logger == nil {
		logger = plugin.NewScopedLogger(nil, p.options.CharacterID, ID, cfg.LogLevel)
	}
	p.mu.Lock()
	p.options.Config = cfg
	p.logger = logger
	p.startedAt = time.Now()
	p.active = true
	p.mu.Unlock()
	p.registerTools(c)
	c.AddPrompt(p.guidance) // 固定文案，标记为稳定段落进入缓存前缀
	logger.Info("host_tools.started", map[string]any{"characterId": p.options.CharacterID, "tools": []string{ToolGetTime, ToolGetStatus}, "readOnly": true})
	return nil
}

func (p *Plugin) guidance(plugin.PromptRequest) []plugin.PromptContribution {
	p.mu.RLock()
	active := p.active
	p.mu.RUnlock()
	if !active {
		return nil
	}
	return []plugin.PromptContribution{{Name: "host-tools.guidance", Order: 350, Stable: true, Text: "本人物启用了官方只读宿主工具。主人问现在几点、日期、星期或时区时，调用 host_get_time 获取运行 XDerChatBot 的电脑实时时间，不要凭空猜时间；问电脑负载、CPU、内存、系统版本、开机多久或服务运行状态时，调用 host_get_status。它们只返回结构化只读数据，不执行 shell、不读写文件，也不会访问浏览器或手机所在的设备；查询失败或字段缺失时如实说明。"}}
}

func (p *Plugin) Stop(context.Context) error {
	p.mu.Lock()
	wasActive := p.active
	p.active = false
	logger := p.logger
	p.mu.Unlock()
	if wasActive && logger != nil {
		logger.Info("host_tools.stopped", map[string]any{"characterId": p.options.CharacterID})
	}
	return nil
}

// Busy is always false: every tool call is a bounded read-only snapshot.
func (p *Plugin) Busy() bool { return false }

func (p *Plugin) Diagnostics() any {
	p.mu.RLock()
	active, started := p.active, p.startedAt
	p.mu.RUnlock()
	up := int64(0)
	if active {
		up = time.Since(started).Milliseconds()
	}
	return map[string]any{"characterId": p.options.CharacterID, "active": active, "uptimeMs": up, "mode": "read_only", "tools": []string{ToolGetTime, ToolGetStatus}, "toolCount": 2, "totalCalls": p.totalCalls.Load(), "failedCalls": p.failedCalls.Load(), "lastDurationMs": p.lastDurationMs.Load()}
}

func (p *Plugin) runQuery(ctx context.Context, tool string, fn func(context.Context) (any, error)) (string, error) {
	started := time.Now()
	value, err := fn(ctx)
	duration := time.Since(started).Milliseconds()
	p.totalCalls.Add(1)
	p.lastDurationMs.Store(duration)
	fields := map[string]any{"characterId": p.options.CharacterID, "tool": tool, "durationMs": duration, "ok": err == nil}
	p.mu.RLock()
	logger := p.logger
	p.mu.RUnlock()
	if err != nil {
		p.failedCalls.Add(1)
		if logger != nil {
			logger.Warn("host_tools.query", fields)
		}
		return "", err
	}
	if logger != nil {
		logger.Info("host_tools.query", fields)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
