package voiceplugin

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"xder-chat-bot/server/internal/httpwire"
	"xder-chat-bot/server/internal/plugin"
	"xder-chat-bot/server/internal/voice"
)

// responseRecorder is the narrow writer surface used by the handlers moved
// from the core API. The real host recorder satisfies http.ResponseWriter and
// preserves Flush/Unwrap for SSE and WebSocket upgrades.
type responseRecorder = http.ResponseWriter

func jsonRequestBody(request *http.Request) ([]byte, error) { return httpwire.JSON(request) }

func bufferRequestBody(request *http.Request) ([]byte, bool) { return httpwire.Buffer(request) }

func trimJS(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\ufeff', '\u2028', '\u2029':
			return true
		}
		return unicode.Is(unicode.Zs, r)
	})
}

func respondJSON(writer http.ResponseWriter, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		return
	}
	header := writer.Header()
	header.Set("Content-Type", "application/json; charset=utf-8")
	header.Set("Content-Length", strconv.Itoa(len(payload)))
	writer.WriteHeader(status)
	_, _ = writer.Write(payload)
}

const uuidRE = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

func (p *Plugin) registerRoutes(c *plugin.Context) error {
	routes := []plugin.Route{
		{Method: http.MethodGet, Pattern: `/voice/status`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, _ *http.Request) error {
				respondJSON(w, http.StatusOK, p.voiceStatus())
				return nil
			})
		}},
		{Method: http.MethodPost, Pattern: `/voice/prepare`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, _ *http.Request) error { return p.handleVoicePrepare(w) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/tts`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceTTS(w, r) })
		}},
		{Method: http.MethodGet, Pattern: `/voice/stream`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceStream(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/voices`, BodyLimit: 16 << 20, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceClone(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/transcribe`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceTranscribe(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/call-request`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceCallRequest(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/call-end`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleVoiceCallEnd(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/calls`, Handler: func(w http.ResponseWriter, r *http.Request, _ map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error { return p.handleCreateVoiceCall(w, r) })
		}},
		{Method: http.MethodPost, Pattern: `/voice/calls/(?P<callID>` + uuidRE + `)/status`, Handler: func(w http.ResponseWriter, r *http.Request, params map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error {
				return p.handleUpdateVoiceCall(w, r, params["callID"])
			})
		}},
		{Method: http.MethodPost, Pattern: `/voice/calls/(?P<callID>` + uuidRE + `)/clips`, Handler: func(w http.ResponseWriter, r *http.Request, params map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error {
				return p.handleCreateVoiceCallClip(w, r, params["callID"])
			})
		}},
		{Method: http.MethodPut, Pattern: `/voice/call-clips/(?P<clipID>` + uuidRE + `)/audio`, Handler: func(w http.ResponseWriter, r *http.Request, params map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error {
				return p.handlePutVoiceCallClipAudio(w, r, params["clipID"])
			})
		}},
		{Method: http.MethodGet, Pattern: `/voice/messages/(?P<audioID>` + uuidRE + `)`, Handler: func(w http.ResponseWriter, r *http.Request, params map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error {
				return p.handleGetVoiceAudio(w, r, params["audioID"])
			})
		}},
		{Method: http.MethodPut, Pattern: `/messages/(?P<messageID>` + uuidRE + `)/audio`, Handler: func(w http.ResponseWriter, r *http.Request, params map[string]string) error {
			return p.track(w, r, func(w http.ResponseWriter, r *http.Request) error {
				return p.handlePutMessageAudio(w, r, params["messageID"])
			})
		}},
	}
	p.mu.RLock()
	cfg := p.config
	p.mu.RUnlock()
	audioEnabled := cfg.MessagesEnabled || cfg.CallsEnabled
	for _, route := range routes {
		pattern := strings.TrimPrefix(route.Pattern, "^")
		if !audioEnabled && pattern != `/voice/status` {
			continue
		}
		if strings.Contains(pattern, "call") && !cfg.CallsEnabled {
			continue
		}
		if strings.HasPrefix(pattern, `/voice/messages/`) || strings.HasPrefix(pattern, `/messages/`) {
			if !cfg.MessagesEnabled {
				continue
			}
		}
		if err := c.AddRoute(route); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plugin) registerVoiceSocket(socket *voice.WebSocket) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.active {
		return false
	}
	p.socketsMu.Lock()
	if p.sockets == nil {
		p.sockets = make(map[*voice.WebSocket]struct{})
	}
	p.sockets[socket] = struct{}{}
	p.socketsMu.Unlock()
	return true
}

func (p *Plugin) unregisterVoiceSocket(socket *voice.WebSocket) {
	p.socketsMu.Lock()
	delete(p.sockets, socket)
	p.socketsMu.Unlock()
}
