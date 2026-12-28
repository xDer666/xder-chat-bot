package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/httpwire"
	"xder-chat-bot/server/internal/model"
)

func isKnownAPIRoute(method, path string) bool {
	rest := strings.TrimPrefix(path, domain.APIPrefix)
	switch rest {
	case "/status", "/memory/status":
		return method == http.MethodGet
	case "/model-settings":
		return method == http.MethodGet || method == http.MethodPut
	case "/model-settings/test":
		return method == http.MethodPost
	case "/sessions":
		return method == http.MethodGet || method == http.MethodPost
	case "/characters":
		return method == http.MethodGet || method == http.MethodPost
	}
	if rest == "" || rest[0] != '/' {
		return false
	}
	segments := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	// A bundled plugin interface may end in a slash (`.../ui/`), which the host
	// resolves to the manifest entry. That single shape is exempt from the
	// empty-segment rule below; every other route keeps rejecting one.
	if isPluginUIRoute(method, segments) {
		return true
	}
	// The Live2D asset surface is the only family whose depth varies, and the only
	// one where a trailing slash addresses a model folder. It accepts GET/HEAD
	// only and validates its own segments (see live2d.go), so it is checked
	// before the empty-segment rule below.
	if isLive2DRoute(method, segments) {
		return true
	}
	for _, segment := range segments {
		if segment == "" {
			return false
		}
	}
	switch len(segments) {
	case 2:
		return segments[0] == "sessions" && method == http.MethodGet
	case 3:
		if segments[0] == "sessions" && segments[2] == "generations" {
			return method == http.MethodPost
		}
		if segments[0] == "sessions" && segments[2] == "settings" {
			return method == http.MethodGet || method == http.MethodPut
		}
		if segments[0] == "characters" && segments[2] == "plugins" {
			return method == http.MethodGet
		}
		if segments[0] == "characters" && segments[2] == "system-prompts" {
			return method == http.MethodGet || method == http.MethodPut
		}
		if segments[0] == "characters" && segments[2] == "approvals" {
			return method == http.MethodGet
		}
	case 4:
		if segments[0] == "characters" && segments[2] == "approvals" {
			return method == http.MethodPost
		}
		return false
	case 5:
		if segments[0] == "sessions" {
			return segments[1] != "" && segments[2] == "generations" && segments[4] == "stop" && method == http.MethodPost
		}
		if segments[0] == "characters" && segments[2] == "plugins" {
			switch segments[4] {
			case "install", "uninstall":
				return method == http.MethodPost
			case "enabled", "config":
				return method == http.MethodPut
			case "logs":
				return method == http.MethodGet
			}
		}
	}
	return false
}

// isPluginUIRoute reports whether segments address a bundled plugin interface:
// characters/<characterId>/plugins/<pluginId>/ui[/...]. It is the only route
// allowed to carry a single trailing empty segment, which the handler resolves
// to the manifest entry, and the only prefix where that exemption applies.
// Dot segments are refused so the exemption cannot be used to walk the package.
func isPluginUIRoute(method string, segments []string) bool {
	if method != http.MethodGet || len(segments) < 5 {
		return false
	}
	if segments[0] != "characters" || segments[2] != "plugins" || segments[4] != "ui" {
		return false
	}
	if segments[1] == "" || segments[3] == "" {
		return false
	}
	rest := segments[5:]
	if len(rest) > 0 && rest[len(rest)-1] == "" {
		rest = rest[:len(rest)-1]
	}
	for _, segment := range rest {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func (s *Server) routeAPI(writer *responseRecorder, request *http.Request, requestID string) error {
	// Routing precedes body parsing. Unmatched paths/methods are 404 without
	// reading the payload, so malformed JSON, unsupported media types or an
	// oversized body cannot turn a nonexistent route into 400/413/415.
	rest := strings.TrimPrefix(request.URL.Path, domain.APIPrefix)
	// Live2D 模型库的写接口自己解析 multipart，必须在通用请求体预处理与已知路由
	// 白名单之前处理：通用预处理只接受 JSON / 纯文本 / 音频，multipart 会被挡成 415。
	if strings.HasPrefix(rest, live2dAPIPrefix+"/") && s.serveLive2DManage(writer, request) {
		return nil
	}
	if strings.HasPrefix(rest, "/voice/") || strings.HasPrefix(rest, "/messages/") || strings.HasPrefix(rest, "/proactive/") {
		characterID, err := s.requestCharacter(request)
		if err != nil {
			return err
		}
		if match := s.plugins.MatchRoute(characterID, request.Method, rest); match != nil {
			body, err := httpwire.Preprocess(request, match.BodyLimit)
			if err != nil {
				return err
			}
			request = httpwire.WithBody(request, body)
			return match.Handler(writer, request, match.Params)
		}
	}
	if !isKnownAPIRoute(request.Method, request.URL.Path) {
		respondNotFound(writer)
		return nil
	}
	body, err := preprocessRequestBody(request)
	if err != nil {
		return err
	}
	request = withParsedBody(request, body)

	switch rest {
	case "/status":
		if request.Method != http.MethodGet {
			respondNotFound(writer)
			return nil
		}
		characterID, err := s.requestCharacter(request)
		if err != nil {
			return err
		}
		respondJSON(writer, http.StatusOK, domain.Status{Mode: s.modelFor(characterID).config.Mode})
		return nil
	case "/memory/status":
		if request.Method != http.MethodGet {
			respondNotFound(writer)
			return nil
		}
		status := domain.MemoryStatus{}
		if s.memory != nil {
			status = s.memory.Status(request.Context())
		}
		respondJSON(writer, http.StatusOK, status)
		return nil
	case "/model-settings":
		switch request.Method {
		case http.MethodGet:
			characterID, err := s.requestCharacter(request)
			if err != nil {
				return err
			}
			respondJSON(writer, http.StatusOK, config.PublicModelSettings(s.modelFor(characterID).config))
			return nil
		case http.MethodPut:
			return s.handleSaveModelSettings(writer, request)
		default:
			respondNotFound(writer)
			return nil
		}
	case "/model-settings/test":
		if request.Method != http.MethodPost {
			respondNotFound(writer)
			return nil
		}
		return s.handleTestModelSettings(writer, request)
	case "/sessions":
		switch request.Method {
		case http.MethodGet:
			return s.handleListSessions(writer, request)
		case http.MethodPost:
			return s.handleCreateSession(writer, request)
		default:
			respondNotFound(writer)
			return nil
		}
	case "/characters":
		switch request.Method {
		case http.MethodGet:
			return s.handleListCharacters(writer)
		case http.MethodPost:
			return s.handleCreateCharacter(writer, request)
		default:
			respondNotFound(writer)
			return nil
		}
	}

	if rest == "" || rest[0] != '/' {
		respondNotFound(writer)
		return nil
	}
	segments := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	// Every /live2d path validates its own segments, including the trailing slash
	// that addresses a model folder, so it is dispatched before the generic
	// empty-segment rejection.
	if segments[0] == strings.TrimPrefix(live2dAPIPrefix, "/") {
		s.serveLive2D(writer, request)
		return nil
	}
	if !isPluginUIRoute(request.Method, segments) {
		for _, segment := range segments {
			if segment == "" {
				respondNotFound(writer)
				return nil
			}
		}
	}
	if handled, err := s.routeCharacterAPI(writer, request, segments); handled || err != nil {
		return err
	}
	switch len(segments) {
	case 2:
		if segments[0] == "sessions" {
			sessionID := segments[1]
			if !uuidPattern.MatchString(sessionID) {
				return invalidRequest()
			}
			if request.Method != http.MethodGet {
				respondNotFound(writer)
				return nil
			}
			return s.handleGetSession(writer, request, sessionID)
		}
	case 3:
		if segments[0] == "sessions" && segments[2] == "generations" {
			sessionID := segments[1]
			if !uuidPattern.MatchString(sessionID) {
				return invalidRequest()
			}
			if request.Method != http.MethodPost {
				respondNotFound(writer)
				return nil
			}
			return s.handleGeneration(writer, request, requestID, sessionID)
		}
		if segments[0] == "sessions" && segments[2] == "settings" {
			sessionID := segments[1]
			if !uuidPattern.MatchString(sessionID) {
				return invalidRequest()
			}
			switch request.Method {
			case http.MethodGet:
				return s.handleGetSessionSettings(writer, request, sessionID)
			case http.MethodPut:
				return s.handlePutSessionSettings(writer, request, sessionID)
			default:
				respondNotFound(writer)
				return nil
			}
		}
	case 5:
		if segments[0] == "sessions" && segments[2] == "generations" && segments[4] == "stop" {
			sessionID := segments[1]
			generationID := segments[3]
			if !uuidPattern.MatchString(sessionID) || !uuidPattern.MatchString(generationID) {
				return invalidRequest()
			}
			if request.Method != http.MethodPost {
				respondNotFound(writer)
				return nil
			}
			characterID, authErr := s.requestCharacter(request)
			if authErr != nil {
				return authErr
			}
			owner, ownerErr := s.store.GetSessionWithPositions(sessionID)
			if ownerErr != nil {
				return ownerErr
			}
			if owner == nil || owner.Session.CharacterID != characterID {
				return domain.NewRequestError(http.StatusNotFound, "Session not found")
			}
			stopping := s.generations.Stop(sessionID, generationID)
			if stopping {
				s.cancelStream(sessionID, generationID)
			}
			respondJSON(writer, http.StatusOK, domain.StopResult{Stopping: stopping})
			return nil
		}
	}
	respondNotFound(writer)
	return nil
}

func (s *Server) handleListSessions(writer *responseRecorder, request *http.Request) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	sessions, err := s.store.ListSessionsForCharacter(characterID)
	if err != nil {
		return fmt.Errorf("api: list sessions: %w", err)
	}
	respondJSON(writer, http.StatusOK, sessions)
	return nil
}

func (s *Server) handleCreateSession(writer *responseRecorder, request *http.Request) error {
	if requestBody(request).kind != bodyNone {
		return domain.NewRequestError(http.StatusBadRequest, "Session creation takes no body")
	}
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	session, err := s.store.CreateSessionForCharacter(characterID)
	if err != nil {
		return fmt.Errorf("api: create session: %w", err)
	}
	respondJSON(writer, http.StatusCreated, session)
	return nil
}

func (s *Server) handleGetSession(writer *responseRecorder, request *http.Request, sessionID string) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	detail, err := s.store.GetSession(sessionID)
	if err != nil {
		return fmt.Errorf("api: get session: %w", err)
	}
	if detail == nil {
		return domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	if detail.Session.CharacterID != characterID {
		return domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	// Voice data remains in the durable store when the plugin is disabled, but
	// it is not exposed to the UI until an active plugin claims those message
	// types again. Read-time voiceprint names are resolved by the plugin's
	// session decorator rather than by a concrete voice service in the host.
	runtime := s.plugins.Runtime(characterID)
	voiceEnabled := runtime != nil && (runtime.SupportsMessageType(string(domain.MessageTypeVoiceMessage)) || runtime.SupportsMessageType(string(domain.MessageTypeVoiceCall)))
	if !voiceEnabled {
		detail.Calls = []domain.VoiceCallRecord{}
		for index := range detail.Messages {
			detail.Messages[index].Audio = nil
			detail.Messages[index].SpeakerID = ""
			detail.Messages[index].SpeakerName = ""
		}
	} else {
		if runtime != nil {
			// Session decorators may enrich the public view, but attachments are
			// host-owned data and must never enter a plugin callback. Decorate a
			// clone without Images, then restore original images by message id.
			imagesByID := make(map[string][]string, len(detail.Messages))
			decorated := *detail
			decorated.Messages = make([]domain.Message, len(detail.Messages))
			for index, message := range detail.Messages {
				imagesByID[message.ID] = message.Images
				message.Images = nil
				decorated.Messages[index] = message
			}
			runtime.DecorateSession(&decorated)
			for index := range decorated.Messages {
				decorated.Messages[index].Images = imagesByID[decorated.Messages[index].ID]
			}
			*detail = decorated
		}
	}
	respondJSON(writer, http.StatusOK, detail)
	return nil
}

func (s *Server) sessionExists(sessionID string) (bool, error) {
	exists, err := s.store.SessionExists(sessionID)
	if err != nil {
		return false, fmt.Errorf("api: check session: %w", err)
	}
	if !exists {
		return false, domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	return true, nil
}

func (s *Server) handleGetSessionSettings(writer *responseRecorder, request *http.Request, sessionID string) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	session, err := s.store.GetSessionWithPositions(sessionID)
	if err != nil {
		return err
	}
	if session == nil || session.Session.CharacterID != characterID {
		return domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	if _, err := s.sessionExists(sessionID); err != nil {
		return err
	}
	settings, err := s.store.GetSessionSettings(sessionID)
	if err != nil {
		return fmt.Errorf("api: get session settings: %w", err)
	}
	respondJSON(writer, http.StatusOK, settings)
	return nil
}

func (s *Server) handlePutSessionSettings(writer *responseRecorder, request *http.Request, sessionID string) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	session, err := s.store.GetSessionWithPositions(sessionID)
	if err != nil {
		return err
	}
	if session == nil || session.Session.CharacterID != characterID {
		return domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	settings, err := decodeSessionSettingsRequest(raw)
	if err != nil {
		return err
	}
	if _, err := s.sessionExists(sessionID); err != nil {
		return err
	}
	saved, err := s.store.SaveSessionSettings(sessionID, settings)
	if err != nil {
		return fmt.Errorf("api: save session settings: %w", err)
	}
	respondJSON(writer, http.StatusOK, saved)
	return nil
}

func (s *Server) handleTestModelSettings(writer *responseRecorder, request *http.Request) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	settings, err := decodeModelSettingsRequest(raw)
	if err != nil {
		return err
	}
	// 测试和保存共用「留空=沿用已存密钥」的语义，改模型名不必重填密钥。
	if settings.Mode == domain.ModelModeOpenAI && settings.APIKey == nil {
		if stored, storedErr := s.store.GetModelSettings(characterID); storedErr == nil && stored != nil && stored.APIKey != nil {
			settings.APIKey = stored.APIKey
		}
	}
	resolved, err := config.ResolveModelConfig(settings)
	if err != nil {
		return err
	}
	if resolved.Mode == domain.ModelModeOpenAI {
		s.diag.RegisterSecret(resolved.APIKey)
	}
	info := diagnosticModel(resolved)
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probeErr := model.Probe(ctx, resolved)
	duration := elapsedMs(started)
	if probeErr != nil {
		s.logWarn("model.probe", diagnostics.Fields{
			"ok":         false,
			"model":      info,
			"durationMs": duration,
			"error":      probeErr,
		})
		if ctx.Err() == context.DeadlineExceeded || errors.Is(probeErr, context.DeadlineExceeded) {
			return domain.NewRequestError(http.StatusGatewayTimeout, "Model connection timed out")
		}
		return domain.NewRequestError(http.StatusBadGateway, "Model did not return a usable stream")
	}
	s.logInfo("model.probe", diagnostics.Fields{
		"ok":         true,
		"model":      info,
		"durationMs": duration,
	})
	respondJSON(writer, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: true})
	return nil
}

func (s *Server) handleSaveModelSettings(writer *responseRecorder, request *http.Request) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	settings, err := decodeModelSettingsRequest(raw)
	if err != nil {
		return err
	}
	// 留空表示沿用已存密钥：回填后再解析，保存后的适配器才不会拿到空密钥。
	if settings.Mode == domain.ModelModeOpenAI && settings.APIKey == nil {
		if stored, storedErr := s.store.GetModelSettings(characterID); storedErr == nil && stored != nil && stored.APIKey != nil {
			settings.APIKey = stored.APIKey
		}
	}
	resolved, err := config.ResolveModelConfig(settings)
	if err != nil {
		return err
	}
	if resolved.Mode == domain.ModelModeOpenAI {
		s.diag.RegisterSecret(resolved.APIKey)
	}
	adapter := modelAdapter{config: resolved, stream: model.New(resolved, s.mockDelay)}
	// 写库与缓存同一把锁：保存成功后这个角色立刻换成新适配器，其他角色不受影响。
	s.modelMu.Lock()
	saveErr := s.store.SaveModelSettings(characterID, config.ToModelSettingsRequest(resolved))
	if saveErr == nil {
		s.models[characterID] = adapter
	}
	s.modelMu.Unlock()
	if saveErr != nil {
		return fmt.Errorf("api: save model settings: %w", saveErr)
	}
	s.logInfo("model.settings_updated", diagnostics.Fields{"model": diagnosticModel(resolved)})
	respondJSON(writer, http.StatusOK, config.PublicModelSettings(resolved))
	return nil
}

func (s *Server) handleGeneration(writer *responseRecorder, request *http.Request, requestID, sessionID string) error {
	characterID, err := s.requestCharacter(request)
	if err != nil {
		return err
	}
	session, err := s.store.GetSessionWithPositions(sessionID)
	if err != nil {
		return err
	}
	if session == nil || session.Session.CharacterID != characterID {
		return domain.NewRequestError(http.StatusNotFound, "Session not found")
	}
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	generationRequest, err := decodeGenerationRequest(raw)
	if err != nil {
		return err
	}
	selected := s.modelFor(characterID)
	modelName := "mock"
	if selected.config.Mode == domain.ModelModeOpenAI {
		modelName = selected.config.Model
	}
	prepared, err := s.generations.Prepare(
		sessionID,
		generationRequest,
		selected.stream,
		modelName,
		domain.GenerationDiagnosticContext{
			RequestID: requestID,
			Model:     diagnosticModel(selected.config),
		},
	)
	if err != nil {
		return err
	}
	s.streamGeneration(writer, request, prepared, requestID, sessionID, generationRequest.GenerationID)
	return nil
}
