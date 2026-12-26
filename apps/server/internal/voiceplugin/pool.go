package voiceplugin

import (
	"sync"

	"xder-chat-bot/server/internal/voice"
)

// EnginePool owns the expensive shared TTS/ASR engines. Character instances
// only lease them; Breeze is stopped when the last voice instance releases it.
type EnginePool struct {
	mu     sync.Mutex
	paths  voice.Paths
	breeze *voice.BreezeService
	asr    *voice.AsrService
	refs   int
}

func NewEnginePool(voiceRoot string) *EnginePool {
	return &EnginePool{paths: voice.ResolvePaths(voiceRoot)}
}

// Paths exposes immutable host model paths for diagnostics.
func (p *EnginePool) Paths() voice.Paths { return p.paths }

// Acquire leases the shared engines and returns an idempotent release func.
func (p *EnginePool) Acquire() (*voice.BreezeService, *voice.AsrService, func()) {
	p.mu.Lock()
	if p.breeze == nil {
		p.breeze = voice.NewBreezeService(voice.BreezeOptions{ServerExe: p.paths.BreezeServer, Model: p.paths.BreezeModel, VoicesDir: p.paths.BreezeVoices, LogFile: p.paths.BreezeLog})
	}
	if p.asr == nil {
		p.asr = voice.NewAsrService(p.paths.ASRModel, p.paths.ASRTokens, 0)
	}
	p.refs++
	breeze, asr := p.breeze, p.asr
	released := false
	p.mu.Unlock()
	return breeze, asr, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if released {
			return
		}
		released = true
		if p.refs > 0 {
			p.refs--
		}
		if p.refs == 0 && p.breeze != nil {
			p.breeze.Shutdown()
		}
	}
}

// Refs returns the current number of active voice plugin instances.
func (p *EnginePool) Refs() int { p.mu.Lock(); defer p.mu.Unlock(); return p.refs }
