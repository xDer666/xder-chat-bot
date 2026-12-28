// Package voiceplugin packages the voice message, live voice call and
// voiceprint features as one removable native plugin. It owns their HTTP
// surface, prompt guidance, warm engines and live WebSockets. Chat itself only
// sees the generic plugin registry and optional media interfaces.
package voiceplugin

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xder-chat-bot/server/internal/chat"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/store"
	"xder-chat-bot/server/internal/voice"
	"xder-chat-bot/server/internal/voiceprompts"
)

const ID = "voice"

// Options are supplied by the composition root. Store and Generations are
// host-owned core services; GetModel is a read-only callback for the call
// decision turn and never exposes credentials to the plugin.
type Options struct {
	CharacterID string
	DataDir     string
	Store       *store.Store
	Generations *chat.Generations
	Diagnostics *diagnostics.Diagnostics
	Logger      *plugin.Logger
	Pool        *EnginePool
	Config      Config
	GetModel    func(characterID string) (domain.ModelStream, string)
}

// Manifest is the declarative description consumed by the plugin manager and
// API. Slots are stable frontend extension keys, not arbitrary script URLs.
func Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:             ID,
		Name:           "语音消息、通话与声纹",
		Version:        "2.1.0",
		Description:    "聊天语音条、实时语音通话、声纹档案与相关合成/识别接口；支持模型更新当前说话人的声纹姓名与简介；停用后隐藏全部语音入口。",
		Capabilities:   []string{"prompt", "http", "ui", "tools", "config", "logs", "metrics"},
		DefaultEnabled: true,
	}
}

// Definition creates the compiled-in native plugin.
func Definition(options Options) plugin.Definition {
	return plugin.Definition{
		Manifest: Manifest(),
		Factory: func() plugin.Instance {
			return &Plugin{options: options, gate: newAddressGate()}
		},
	}
}

// Plugin is one activation of the voice feature. Mutable runtime resources are
// created in Start and released in Stop; no module-global voice state is kept.
type Plugin struct {
	options Options

	mu          sync.RWMutex
	active      bool
	ctx         context.Context
	cancel      context.CancelFunc
	background  sync.WaitGroup
	breeze      *voice.BreezeService
	asr         *voice.AsrService
	speakers    *voice.SpeakerProfiles
	audio       *voice.AudioStore
	paths       voice.Paths
	activeVoice string
	socketsMu   sync.Mutex
	sockets     map[*voice.WebSocket]struct{}
	inflight    atomic.Int64
	characterID string
	config      Config
	// gate 记住「没叫她」的句子和算好的称呼，供通话模式判断使用。
	gate        *addressGate
	logger      *plugin.Logger
	releasePool func()
	startedAt   time.Time
}

// Start builds private service instances and publishes only manifest-defined
// contributions through the plugin Context.
func (p *Plugin) Start(c *plugin.Context) error {
	if c == nil || p.options.Store == nil || p.options.Generations == nil || p.options.Pool == nil {
		return errors.New("voice plugin dependencies are incomplete")
	}
	cfg := p.options.Config
	if cfg.LogLevel == "" {
		cfg = DefaultConfig()
	}
	audio, err := voice.NewAudioStore(p.options.DataDir)
	if err != nil {
		return err
	}
	paths := p.options.Pool.Paths()
	activeVoice := strings.TrimSpace(cfg.VoiceID)
	if activeVoice == "" {
		activeVoice = voice.ResolveActiveVoiceID()
	}
	modelPath := filepath.Join(paths.Root, "speaker", "3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx")
	profilePath := filepath.Join(p.options.DataDir, "plugins", "voice", "speaker", "profiles.json")
	speakers := voice.NewSpeakerProfilesAt(modelPath, profilePath, voice.SpeakerThresholds{Match: cfg.MatchThreshold, Learn: cfg.LearnThreshold, Merge: cfg.MergeThreshold})
	if err := p.options.Store.RemapSpeakerIDsForCharacter(p.options.CharacterID, speakers.MergeAliases()); err != nil {
		return err
	}
	breeze, asr, releasePool := p.options.Pool.Acquire()
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.active = true
	p.ctx, p.cancel = ctx, cancel
	p.audio, p.speakers, p.asr, p.breeze = audio, speakers, asr, breeze
	p.paths, p.activeVoice = paths, activeVoice
	p.characterID, p.config, p.logger, p.releasePool = p.options.CharacterID, cfg, p.options.Logger, releasePool
	p.startedAt = time.Now()
	p.sockets = make(map[*voice.WebSocket]struct{})
	p.mu.Unlock()

	c.AddMediaServices(audio, speakers)
	c.AddPrompt(p.promptGuidance)
	if cfg.VoiceprintEnabled {
		p.registerSpeakerTools(c)
	}
	c.AddSessionDecorator(p.decorateSession)
	if cfg.MessagesEnabled {
		// 语音条形态由工具选择：模型调用 voice_send_message 即表示这一轮用语音条
		// 回复。工具与消息类型的开关绑在一起，关掉语音条时不会留下一个能切换但没有
		// 合成器的工具。
		p.registerMessageTools(c)
		c.AddMessageType(string(domain.MessageTypeVoiceMessage))
	}
	if cfg.CallsEnabled {
		c.AddMessageType(string(domain.MessageTypeVoiceCall))
	}
	slots := []string{"chat.menu.voice-settings", "settings.voice"}
	if cfg.MessagesEnabled {
		slots = append(slots, "chat.composer.voice-toggle", "chat.composer.voice-bar", "chat.message.voice")
	}
	if cfg.CallsEnabled {
		slots = append(slots, "chat.call.launcher", "chat.record.voice-call", "overlay.voice-call")
	}
	c.AddFrontend(plugin.FrontendContribution{ID: ID, Slots: slots})
	if err := p.registerRoutes(c); err != nil {
		_ = p.Stop(context.Background())
		return err
	}
	// 把租约与引擎进程一起写进日志：下次再出现「两个引擎抢显存」时，
	// 看这一行就知道当时是谁持着租约、内核里到底有几个引擎。
	started := p.options.Pool.Engines()
	p.logInfo("voice.started", diagnostics.Fields{"characterId": p.characterID, "messages": cfg.MessagesEnabled, "calls": cfg.CallsEnabled, "voiceprint": cfg.VoiceprintEnabled, "poolRefs": started.Refs, "engineCount": started.Count, "enginePids": started.PIDs, "engineSpawns": started.Spawns})
	if cfg.WarmOnStart {
		p.startBackgroundTask(func(ctx context.Context) {
			if err := breeze.Prepare(ctx); err != nil {
				p.logWarn("voice.tts_warm_failed", diagnostics.Fields{"error": err})
			} else {
				p.logInfo("voice.tts_ready", nil)
			}
		})
		p.startBackgroundTask(func(ctx context.Context) {
			if err := asr.Load(ctx); err != nil {
				p.logWarn("voice.asr_warm_failed", diagnostics.Fields{"error": err})
			} else {
				p.logInfo("voice.asr_ready", nil)
			}
		})
	}
	return nil
}

// Stop closes live sockets first (so active WebSocket HTTP handlers can return),
// waits for owned background jobs, then stops the TTS child process.
func (p *Plugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	if !p.active {
		p.mu.Unlock()
		return nil
	}
	p.active = false
	cancel := p.cancel
	releasePool := p.releasePool
	characterID := p.characterID
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.closeSockets()
	done := make(chan struct{})
	go func() {
		p.background.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		if releasePool != nil {
			releasePool()
			p.releasePool = nil
		}
		return ctx.Err()
	}
	if releasePool != nil {
		releasePool()
	}
	// 租约归零时 Pool 已经关掉并确认回收了引擎，所以这里 engineCount 期望是 0；
	// 归还租约后仍是 1 说明还有别的实例持着引擎，大于 1 才说明泄漏。
	stopped := EngineSnapshot{PIDs: []int{}}
	if p.options.Pool != nil {
		stopped = p.options.Pool.Engines()
	}
	p.logInfo("voice.stopped", diagnostics.Fields{"characterId": characterID, "poolRefs": stopped.Refs, "engineCount": stopped.Count, "enginePids": stopped.PIDs})
	p.mu.Lock()
	p.breeze, p.asr, p.speakers, p.audio = nil, nil, nil, nil
	p.ctx, p.cancel = nil, nil
	p.releasePool = nil
	p.mu.Unlock()
	return nil
}

// Busy protects live calls and in-flight voice requests from a hot disable.
func (p *Plugin) Busy() bool {
	p.socketsMu.Lock()
	sockets := len(p.sockets)
	p.socketsMu.Unlock()
	return sockets > 0 || p.inflight.Load() > 0
}

func (p *Plugin) startBackgroundTask(task func(context.Context)) {
	p.mu.RLock()
	ctx := p.ctx
	active := p.active
	p.mu.RUnlock()
	if !active || ctx == nil {
		return
	}
	p.background.Add(1)
	go func() {
		defer p.background.Done()
		task(ctx)
	}()
}

func (p *Plugin) track(writer http.ResponseWriter, request *http.Request, next func(http.ResponseWriter, *http.Request) error) error {
	p.inflight.Add(1)
	defer p.inflight.Add(-1)
	return next(writer, request)
}

func (p *Plugin) logInfo(event string, fields diagnostics.Fields) {
	if p.options.Diagnostics != nil {
		defer func() { _ = recover() }()
		p.options.Diagnostics.Info(event, fields)
	}
	if p.logger != nil {
		p.logger.Info(event, map[string]any(fields))
	}
}

func (p *Plugin) logWarn(event string, fields diagnostics.Fields) {
	if p.options.Diagnostics != nil {
		defer func() { _ = recover() }()
		p.options.Diagnostics.Warn(event, fields)
	}
	if p.logger != nil {
		p.logger.Warn(event, map[string]any(fields))
	}
}

func (p *Plugin) logError(event string, fields diagnostics.Fields) {
	if p.options.Diagnostics != nil {
		defer func() { _ = recover() }()
		p.options.Diagnostics.Error(event, fields)
	}
	if p.logger != nil {
		p.logger.Error(event, map[string]any(fields))
	}
}

func (p *Plugin) ready() error {
	p.mu.RLock()
	active := p.active
	p.mu.RUnlock()
	if !active {
		return errors.New("voice plugin is stopped")
	}
	return nil
}

func (p *Plugin) socketSet(socket *voice.WebSocket, add bool) {
	p.socketsMu.Lock()
	if add {
		if p.sockets == nil {
			p.sockets = make(map[*voice.WebSocket]struct{})
		}
		p.sockets[socket] = struct{}{}
	} else {
		delete(p.sockets, socket)
	}
	p.socketsMu.Unlock()
}

func (p *Plugin) closeSockets() {
	p.socketsMu.Lock()
	sockets := make([]*voice.WebSocket, 0, len(p.sockets))
	for socket := range p.sockets {
		sockets = append(sockets, socket)
	}
	p.sockets = map[*voice.WebSocket]struct{}{}
	p.socketsMu.Unlock()
	for _, socket := range sockets {
		_ = socket.Close()
	}
}

func (p *Plugin) currentModel() (domain.ModelStream, string) {
	if p.options.GetModel == nil {
		return nil, "unknown"
	}
	return p.options.GetModel(p.characterID)
}

func (p *Plugin) promptGuidance(request plugin.PromptRequest) []plugin.PromptContribution {
	p.mu.RLock()
	cfg := p.config
	p.mu.RUnlock()
	trimmed := strings.TrimSpace(request.MessageType)
	guidance := ""
	switch domain.MessageType(trimmed) {
	case domain.MessageTypeVoiceCall, "":
		if cfg.CallsEnabled && (request.Trigger == "incoming_call" || trimmed == string(domain.MessageTypeVoiceCall)) {
			guidance = voiceprompts.VoiceCallGuidance
		}
	case domain.MessageTypeVoiceMessage:
		if cfg.MessagesEnabled {
			if request.VoiceReply {
				// 形态已经由调用方定死（桌面陪伴总会出声），再让模型选一次只是浪费一次往返。
				guidance = voiceprompts.VoiceMessageForcedGuidance
			} else {
				guidance = voiceprompts.VoiceMessageGuidance
			}
		}
	}
	if guidance == "" && trimmed == string(domain.MessageTypeText) {
		if cfg.MessagesEnabled {
			guidance = voiceprompts.TextMessageGuidance
		} else {
			guidance = persona.TextOnlyGuidance
		}
	}
	if guidance == "" {
		return nil
	}
	if !cfg.VoiceprintEnabled && guidance != persona.TextOnlyGuidance {
		// Time and bubble-delimiter guidance stay even when voiceprint is off.
		guidance = strings.TrimSpace(strings.Replace(guidance, "\n\n"+voiceprompts.VoiceprintGuidance, "", 1))
	}
	// 同一消息类型下的文案完全固定，可以进缓存前缀；类型切换时前缀变化，代价仅限该轮。
	return []plugin.PromptContribution{{Name: "voice.message-guidance", Order: 100, Stable: true, Text: guidance}}
}

// Diagnostics is the JSON-safe health/data snapshot for the character plugin page.
func (p *Plugin) Diagnostics() any {
	p.mu.RLock()
	cfg, characterID, started := p.config, p.characterID, p.startedAt
	audio, speakers := p.audio, p.speakers
	active := p.active
	p.mu.RUnlock()
	// 先取完快照再调用 voiceStatus：它自己要读锁，放在 RLock 里会变成重入读取。
	status := p.voiceStatus()
	audioStats, profileCount := voice.AudioStoreStats{}, 0
	if audio != nil {
		audioStats = audio.Stats()
	}
	if speakers != nil {
		profileCount = speakers.SpeakerProfileCount()
	}
	// engines 报告「本应用现在有几个 breeze-server 进程、PID 是多少、累计拉起过几次」。
	// 以后在插件面板上就能看出泄漏（count > 1），不必再靠 nvidia-smi 和任务管理器对账。
	engines := EngineSnapshot{PIDs: []int{}}
	if p.options.Pool != nil {
		engines = p.options.Pool.Engines()
	}
	upMs := int64(0)
	if active {
		upMs = time.Since(started).Milliseconds()
	}
	tools := []string{}
	if cfg.MessagesEnabled {
		tools = append(tools, voiceMessageToolName)
	}
	if cfg.VoiceprintEnabled {
		tools = append(tools, speakerUpdateToolName)
	}
	return map[string]any{"characterId": characterID, "active": active, "uptimeMs": upMs, "voice": status, "speakerProfiles": profileCount, "audioFiles": audioStats.Files, "audioBytes": audioStats.Bytes, "poolRefs": engines.Refs, "engines": engines, "tools": tools}
}

// decorateSession makes a learned voiceprint name authoritative at read time,
// including historical voice bars and call clips. It only runs while active.
func (p *Plugin) decorateSession(detail *domain.SessionDetail) {
	if detail == nil {
		return
	}
	p.mu.RLock()
	speakers := p.speakers
	p.mu.RUnlock()
	if speakers == nil {
		return
	}
	for index := range detail.Messages {
		if id := detail.Messages[index].SpeakerID; id != "" {
			if name := speakers.DisplayName(id); name != "" {
				detail.Messages[index].SpeakerName = name
			}
		}
	}
	for callIndex := range detail.Calls {
		for clipIndex := range detail.Calls[callIndex].Clips {
			clip := &detail.Calls[callIndex].Clips[clipIndex]
			if clip.Role == "user" && clip.SpeakerID != "" {
				if name := speakers.DisplayName(clip.SpeakerID); name != "" {
					clip.SpeakerName = name
				}
			}
		}
	}
}
