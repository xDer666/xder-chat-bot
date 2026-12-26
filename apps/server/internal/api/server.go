// Package api wires the HTTP surface of XDerChatBot: routing, strict request
// validation, same-origin guards, SSE streaming, static files and the local
// voice/audio endpoints. It composes the internal packages without changing
// their persistence or model contracts.
package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"xder-chat-bot/server/internal/approval"
	"xder-chat-bot/server/internal/chat"
	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/memory"
	"xder-chat-bot/server/internal/model"
	"xder-chat-bot/server/internal/pluginhost"
	"xder-chat-bot/server/internal/promptsettings"
	"xder-chat-bot/server/internal/store"
)

// Options controls the server. DataDir and VoiceRoot default from the
// environment when empty. Memory nil uses the local memory client unless
// DisableMemory is set. InitialModel is used only when no saved model settings
// exist, matching createApp in the TypeScript server.
type Options struct {
	DataDir       string
	InitialModel  *config.ModelConfig
	MockDelay     time.Duration
	AllowLAN      bool
	WebRoot       string
	VoiceRoot     string
	Memory        domain.MemoryService
	DisableMemory bool
	Diagnostics   *diagnostics.Diagnostics
	// WarmVoice loads the local TTS/ASR engines in the background as soon as
	// the server starts, instead of waiting for the first voice-mode tap.
	// Left off in tests so they never launch real model processes.
	WarmVoice bool
	// DisableCorePlugins keeps the automatic install/enable of core plugins off.
	// Tests that assert host-only prompt assembly set it; production never does.
	DisableCorePlugins bool
}

type modelAdapter struct {
	config config.ModelConfig
	stream domain.ModelStream
}

// Server is an HTTP handler with an owned SQLite store, model stream and voice
// services. Close is idempotent and must be called after the HTTP listener has
// stopped accepting requests (or concurrently with a graceful shutdown).
type Server struct {
	dataDir  string
	allowLAN bool

	diag        *diagnostics.Diagnostics
	store       *store.Store
	memory      domain.MemoryService
	generations *chat.Generations
	plugins     *pluginhost.Manager
	prompts     *promptsettings.Store
	approvals   *approval.Broker

	mockDelay time.Duration
	// 模型接入属于人物卡：每个角色一份适配器，首次用到时按 character_id 读库并缓存，
	// 保存设置时覆盖。fallback 是该人物还没保存过时用的配置（显式传入或环境变量）。
	modelMu    sync.RWMutex
	models     map[string]modelAdapter
	fallback   modelAdapter
	webRoot    string
	staticRoot *os.Root
	requestSeq atomic.Uint64

	lifeMu       sync.Mutex
	lifeCond     *sync.Cond
	closing      bool
	activeCount  int
	shutdownCtx  context.Context
	shutdownStop context.CancelFunc
	backgroundWG sync.WaitGroup
	streamsMu    sync.Mutex
	streams      map[string]context.CancelFunc
	closeOnce    sync.Once
	closeErr     error
}

// New constructs a fully initialized server. It opens the data directory,
// restores the persisted model settings (or the supplied/environment config),
// starts the configured memory adapter and voice services, and records startup
// diagnostics. Errors are logged as server.ready_failed before returning.
func New(options Options) (*Server, error) {
	dataDir := options.DataDir
	if dataDir == "" {
		resolved, err := config.ReadDataDir()
		if err != nil {
			return nil, err
		}
		dataDir = resolved
	}
	diag := options.Diagnostics
	if diag == nil {
		diag = diagnostics.New(dataDir)
	}
	fail := func(err error) (*Server, error) {
		diag.Error("server.ready_failed", diagnostics.Fields{"error": err})
		return nil, err
	}

	conversationStore, err := store.Open(dataDir)
	if err != nil {
		return fail(err)
	}
	initialConfig, err := resolveInitialModel(options.InitialModel)
	if err != nil {
		_ = conversationStore.Close()
		return fail(err)
	}
	if initialConfig.Mode == domain.ModelModeOpenAI {
		diag.RegisterSecret(initialConfig.APIKey)
	}
	diag.Info("server.model_configured", diagnostics.Fields{"model": diagnosticModel(initialConfig)})

	var memoryService domain.MemoryService
	if !options.DisableMemory {
		if options.Memory != nil {
			memoryService = options.Memory
		} else {
			memoryService = memory.NewClient(memory.ReadSettings(dataDir), func(message string) {
				diag.Warn("memory.service_unavailable", diagnostics.Fields{"message": message})
			})
		}
	}

	// Core generations only know optional media interfaces. The concrete
	// audio store, voiceprint directory and engine processes belong to the
	// voice plugin and are installed by its Start hook.
	generations := chat.NewGenerations(conversationStore, nil, memoryService, nil, nil, diag)
	promptStore := promptsettings.New(dataDir)
	generations.SetPromptSettings(promptStore)

	staticRoot, staticEnabled, err := openStaticRoot(options.WebRoot)
	if err != nil {
		generations.Shutdown()
		_ = conversationStore.Close()
		return fail(err)
	}

	server := &Server{
		dataDir:     dataDir,
		allowLAN:    options.AllowLAN,
		diag:        diag,
		store:       conversationStore,
		memory:      memoryService,
		generations: generations,
		prompts:     promptStore,
		mockDelay:   options.MockDelay,
		models:      make(map[string]modelAdapter),
		fallback: modelAdapter{
			config: initialConfig,
			stream: model.New(initialConfig, options.MockDelay),
		},
		webRoot: options.WebRoot,
	}
	if staticEnabled {
		server.staticRoot = staticRoot
	}
	server.lifeCond = sync.NewCond(&server.lifeMu)
	server.shutdownCtx, server.shutdownStop = context.WithCancel(context.Background())
	server.streams = make(map[string]context.CancelFunc)
	server.approvals = approval.NewBroker()
	manager, err := pluginhost.New(pluginhost.Options{DataDir: dataDir, VoiceRoot: options.VoiceRoot, WarmVoice: options.WarmVoice, DisableCorePlugins: options.DisableCorePlugins, Store: conversationStore, Generations: generations, Diagnostics: diag, GetModel: server.voiceModel, Approvals: server.approvals})
	if err != nil {
		server.shutdownStop()
		generations.Shutdown()
		if server.staticRoot != nil {
			_ = server.staticRoot.Close()
		}
		_ = conversationStore.Close()
		return fail(err)
	}
	server.plugins = manager
	generations.SetPluginResolver(manager)

	memoryEnabled := memoryService != nil && memoryService.Enabled()
	diag.Info("server.ready", diagnostics.Fields{
		"model":         diagnosticModel(initialConfig),
		"memoryEnabled": memoryEnabled,
		"plugins":       "character-scoped",
		"dataDir":       dataDir,
	})
	return server, nil
}

// resolveInitialModel 只决定「某个角色还没保存过模型接入时用什么」：显式传入的配置
// 优先，否则读环境变量。角色自己保存过的值在 modelFor 里按 character_id 现查，
// 所以这里不再读库——否则全局默认值会被某个角色的保存值顶掉。
func resolveInitialModel(supplied *config.ModelConfig) (config.ModelConfig, error) {
	if supplied != nil {
		return *supplied, nil
	}
	return config.ReadModelConfig()
}

func openStaticRoot(webRoot string) (*os.Root, bool, error) {
	if webRoot == "" {
		return nil, false, nil
	}
	indexPath := filepath.Join(webRoot, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, nil
	}
	if info.IsDir() {
		return nil, false, nil
	}
	root, err := os.OpenRoot(webRoot)
	if err != nil {
		return nil, false, fmt.Errorf("open web root: %w", err)
	}
	return root, true, nil
}

func diagnosticModel(cfg config.ModelConfig) domain.DiagnosticModelInfo {
	if cfg.Mode == domain.ModelModeOpenAI {
		hasKey := cfg.APIKey != ""
		return domain.DiagnosticModelInfo{
			Mode:      "openai",
			Name:      cfg.Model,
			BaseURL:   cfg.BaseURL,
			HasAPIKey: &hasKey,
		}
	}
	hasKey := false
	return domain.DiagnosticModelInfo{
		Mode:      "mock",
		Name:      "mock",
		HasAPIKey: &hasKey,
	}
}

// modelFor returns the model adapter one character is currently using. A saved
// row wins; a character without one falls back to the startup default (the
// explicit option or the environment). Results are cached per character and
// replaced on save, so two characters never share or overwrite each other.
func (s *Server) modelFor(characterID string) modelAdapter {
	s.modelMu.RLock()
	adapter, ok := s.models[characterID]
	s.modelMu.RUnlock()
	if ok {
		return adapter
	}
	adapter = s.resolveModel(characterID)
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	if existing, ok := s.models[characterID]; ok {
		return existing
	}
	s.models[characterID] = adapter
	return adapter
}

// resolveModel reads one character's saved settings. A missing or unreadable row
// must not take the chat down, so it logs and uses the startup default.
func (s *Server) resolveModel(characterID string) modelAdapter {
	saved, err := s.store.GetModelSettings(characterID)
	if err != nil {
		s.diag.Warn("model.settings_unreadable", diagnostics.Fields{"characterId": characterID, "error": err})
		return s.defaultModel()
	}
	if saved == nil {
		return s.defaultModel()
	}
	resolved, err := config.ResolveModelConfig(*saved)
	if err != nil {
		s.diag.Warn("model.settings_invalid", diagnostics.Fields{"characterId": characterID, "error": err})
		return s.defaultModel()
	}
	if resolved.Mode == domain.ModelModeOpenAI {
		s.diag.RegisterSecret(resolved.APIKey)
	}
	return modelAdapter{config: resolved, stream: model.New(resolved, s.mockDelay)}
}

func (s *Server) defaultModel() modelAdapter {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	return s.fallback
}

// voiceModel is the narrow read-only callback given to the voice plugin for
// the incoming-call decision. It exposes no model configuration or API key.
func (s *Server) voiceModel(characterID string) (domain.ModelStream, string) {
	current := s.modelFor(characterID)
	name := "mock"
	if current.config.Mode == domain.ModelModeOpenAI {
		name = current.config.Model
	}
	return current.stream, name
}

// Handler returns the HTTP handler. ServeHTTP is implemented directly by
// Server, so the handler shares the same lifecycle as Close.
func (s *Server) Handler() http.Handler {
	return s
}

// Close stops new requests, cancels and waits for every active generation
// (including persistence, memory write reports and background compaction),
// stops native plugins (closing WebSockets and owned engines), waits for active
// HTTP handlers, and finally closes SQLite.
// It is safe to call more than once.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.lifeMu.Lock()
		s.closing = true
		s.lifeMu.Unlock()
		var errs []error
		if s.plugins != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := s.plugins.Close(stopCtx); err != nil {
				errs = append(errs, err)
			}
			cancel()
		}

		if s.generations != nil {
			// Set the shutdown cancellation cause first so blocked SSE writes
			// cannot race ahead and record a generic failed/null terminal state.
			// Then release the write interrupts and wait for persistence.
			s.generations.BeginShutdown()
			if s.shutdownStop != nil {
				s.shutdownStop()
			}
			s.generations.Shutdown()
		} else {
			if s.shutdownStop != nil {
				s.shutdownStop()
			}
			if s.memory != nil {
				s.memory.Shutdown()
			}
		}
		s.waitForRequests()
		s.backgroundWG.Wait()
		if s.staticRoot != nil {
			_ = s.staticRoot.Close()
		}
		if s.store != nil {
			if err := s.store.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *Server) startBackgroundTask(task func(context.Context)) bool {
	s.lifeMu.Lock()
	if s.closing {
		s.lifeMu.Unlock()
		return false
	}
	s.backgroundWG.Add(1)
	s.lifeMu.Unlock()
	go func() {
		defer s.backgroundWG.Done()
		task(s.shutdownCtx)
	}()
	return true
}

func (s *Server) beginRequest() bool {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.closing {
		return false
	}
	s.activeCount++
	return true
}

func (s *Server) endRequest() {
	s.lifeMu.Lock()
	if s.activeCount > 0 {
		s.activeCount--
	}
	if s.activeCount == 0 && s.lifeCond != nil {
		s.lifeCond.Broadcast()
	}
	s.lifeMu.Unlock()
}

func (s *Server) waitForRequests() {
	s.lifeMu.Lock()
	for s.activeCount > 0 {
		s.lifeCond.Wait()
	}
	s.lifeMu.Unlock()
}
