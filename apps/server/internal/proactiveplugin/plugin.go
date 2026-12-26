// Package proactiveplugin gives a character a bounded autonomous life: she
// accumulates drive from time and real conversations, may wake only through
// host-owned gates, and can choose to speak, write a private diary/note, or
// remain silent. Tool autonomy beyond these private files is intentionally out
// of scope for v1.
package proactiveplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/store"
)

const (
	ID      = "proactive"
	Version = "1.0.0"
)

type Options struct {
	CharacterID  string
	CharacterDir string
	Config       Config
	Logger       *plugin.Logger
	Store        *store.Store
	GetModel     func(characterID string) (domain.ModelStream, string)
}

func Manifest() plugin.Manifest {
	return plugin.Manifest{ID: ID, Name: "主动生活", Version: Version, Description: "官方原生自主生活插件：以攒劲、真实对话和作息决定主动来找主人、写私密日记/便条或保持沉默；有预算、退避、透明账本与主人控制，不开放任意电脑工具。", Capabilities: []string{"http", "config", "logs", "metrics"}, DefaultEnabled: true}
}

func Definition(options Options) plugin.Definition {
	return plugin.Definition{Manifest: Manifest(), Factory: func() plugin.Instance { return &Plugin{options: options} }}
}

type Plugin struct {
	options Options

	mu        sync.RWMutex
	active    bool
	ctx       context.Context
	cancel    context.CancelFunc
	config    Config
	logger    *plugin.Logger
	state     persistedState
	statePath string
	wg        sync.WaitGroup
	cycleMu   sync.Mutex
}

func (p *Plugin) Start(c *plugin.Context) error {
	if c == nil || p.options.Store == nil || p.options.GetModel == nil || p.options.CharacterDir == "" {
		return errors.New("proactive plugin dependencies are incomplete")
	}
	cfg := p.options.Config
	if cfg.Location == nil {
		parsed, err := ParseConfig([]byte("{}"))
		if err != nil {
			return err
		}
		cfg = parsed
	}
	logger := p.options.Logger
	if logger == nil {
		logger = plugin.NewScopedLogger(nil, p.options.CharacterID, ID, cfg.LogLevel)
	}
	path := statePath(p.options.CharacterDir)
	state, err := loadState(path)
	if err != nil {
		backup := path + ".corrupt-" + strconv.FormatInt(time.Now().Unix(), 10)
		_ = os.Rename(path, backup)
		logger.Warn("proactive.state_recovered", map[string]any{"characterId": p.options.CharacterID, "error": err.Error()})
		state = newState()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.active = true
	p.ctx = ctx
	p.cancel = cancel
	p.config = cfg
	p.logger = logger
	p.state = state
	p.statePath = path
	p.mu.Unlock()
	if err := p.registerRoutes(c); err != nil {
		_ = p.Stop(context.Background())
		return err
	}
	p.wg.Add(1)
	go p.loop(ctx)
	logger.Info("proactive.started", map[string]any{"characterId": p.options.CharacterID, "enabled": cfg.Enabled, "maxPerDay": cfg.MaxPerDay, "quietMinutes": cfg.QuietMinutes, "allowSelfActions": cfg.AllowSelfActions})
	return nil
}

func (p *Plugin) loop(ctx context.Context) {
	defer p.wg.Done()
	p.mu.RLock()
	interval := time.Duration(p.config.CheckIntervalSeconds) * time.Second
	p.mu.RUnlock()
	if interval < 5*time.Second {
		interval = 30 * time.Second
	}
	p.runCycle(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.mu.RLock()
			next := time.Duration(p.config.CheckIntervalSeconds) * time.Second
			p.mu.RUnlock()
			if next >= 5*time.Second && next != interval {
				interval = next
				ticker.Reset(interval)
			}
			p.runCycle(ctx)
		}
	}
}

func (p *Plugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	if !p.active {
		p.mu.Unlock()
		return nil
	}
	p.active = false
	cancel := p.cancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() { p.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	p.mu.RLock()
	logger := p.logger
	p.mu.RUnlock()
	if logger != nil {
		logger.Info("proactive.stopped", map[string]any{"characterId": p.options.CharacterID})
	}
	return nil
}

func (p *Plugin) Busy() bool { return false }

func (p *Plugin) logInfo(event string, fields map[string]any) {
	p.mu.RLock()
	logger := p.logger
	characterID := p.options.CharacterID
	p.mu.RUnlock()
	if logger != nil {
		if fields == nil {
			fields = map[string]any{}
		}
		fields["characterId"] = characterID
		logger.Info(event, fields)
	}
}

func (p *Plugin) logWarn(event string, fields map[string]any) {
	p.mu.RLock()
	logger := p.logger
	characterID := p.options.CharacterID
	p.mu.RUnlock()
	if logger != nil {
		if fields == nil {
			fields = map[string]any{}
		}
		fields["characterId"] = characterID
		logger.Warn(event, fields)
	}
}

// Diagnostics is the non-secret view shown in the character plugin center.
func (p *Plugin) Diagnostics() any {
	p.mu.RLock()
	cfg, state, active := p.config, p.state, p.active
	p.mu.RUnlock()
	now := time.Now()
	lastDrive := parseStoredTime(state.LastDriveAt)
	shownDrive := state.Drive
	if !lastDrive.IsZero() && now.After(lastDrive) {
		hours := math.Min(24, now.Sub(lastDrive).Hours())
		delta := hours * driveRatePerHour(cfg, unansweredCount(state, parseStoredTime(state.ObservedUserAt)))
		shownDrive = roundDrive(shownDrive + delta)
	}
	threshold := effectiveDriveThreshold(cfg, state)
	recent := state.Recent
	if len(recent) > 20 {
		recent = recent[len(recent)-20:]
	}
	entries := state.Entries
	if len(entries) > 12 {
		entries = entries[len(entries)-12:]
	}
	return map[string]any{
		"characterId": p.options.CharacterID, "active": active, "enabled": cfg.Enabled, "allowSelfActions": cfg.AllowSelfActions, "drive": shownDrive, "drivePercent": math.Round(shownDrive*1000) / 10, "driveThreshold": threshold, "thresholdPercent": math.Round(threshold*1000) / 10, "effectiveThreshold": threshold, "maxPerDay": cfg.MaxPerDay, "spokenToday": state.SpokenToday, "maxSilentPerDay": cfg.MaxSilentPerDay, "quietToday": state.QuietToday, "totalSpoken": state.TotalSpoken, "totalSilent": state.TotalSilent, "totalActions": state.TotalActions, "totalFailures": state.TotalFailures, "unanswered": unansweredCount(state, parseStoredTime(state.ObservedUserAt)), "consecutiveSilent": state.ConsecutiveSilent, "failureStreak": state.FailureStreak, "lastSpokeAt": state.LastSpokeAt, "lastWakeAt": state.LastWakeAt, "lastWakeKind": state.LastWakeKind, "lastOutcome": state.LastOutcome, "lastGateReason": state.LastGateReason, "lastGateAt": state.LastGateAt, "recent": recent, "entries": entries, "timezone": cfg.Timezone, "quietStart": cfg.QuietStart, "quietEnd": cfg.QuietEnd, "quietMinutes": cfg.QuietMinutes, "minGapMinutes": cfg.MinGapMinutes, "modelTimeoutSeconds": cfg.ModelTimeoutSeconds, "checkIntervalSeconds": cfg.CheckIntervalSeconds, "mode": "bounded_autonomy", "tools": []string{}, "limits": map[string]any{"maxSpeechRunes": maxProactiveSpeech, "maxDiaryRunes": maxDiaryRunes, "maxNoteRunes": maxNoteRunes}, "recentRecordsLimit": maxRecentRecords,
	}
}

func respondJSON(writer http.ResponseWriter, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		return
	}
	if writer.Header().Get("Content-Type") == "" {
		writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	writer.WriteHeader(status)
	_, _ = writer.Write(payload)
}

func (p *Plugin) registerRoutes(c *plugin.Context) error {
	return c.AddRoute(plugin.Route{Method: http.MethodPost, Pattern: `/proactive/check`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
		p.mu.RLock()
		active := p.active
		p.mu.RUnlock()
		if !active {
			respondJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "proactive plugin is stopped"})
			return nil
		}
		result := p.runCycle(r.Context())
		respondJSON(w, http.StatusOK, result)
		return nil
	}})
}

// Interface checks keep lifecycle mistakes visible at compile time.
var (
	_ plugin.Instance     = (*Plugin)(nil)
	_ plugin.BusyReporter = (*Plugin)(nil)
)

func (p *Plugin) logCycle(result CycleResult) {
	fields := map[string]any{"outcome": result.Outcome, "durationMs": result.DurationMs, "drive": result.Drive, "driveThreshold": result.Threshold, "characters": result.Chars}
	if result.Outcome == "failed" {
		fields["reasonCategory"] = result.Reason
		p.logWarn("proactive.cycle", fields)
		return
	}
	p.logInfo("proactive.cycle", fields)
}

func (p *Plugin) String() string { return fmt.Sprintf("proactive[%s]", p.options.CharacterID) }
