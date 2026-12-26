package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/pluginhost"
)

const characterHeader = "X-Xder-Character-Id"

func (s *Server) requestCharacter(request *http.Request) (string, error) {
	id := strings.TrimSpace(request.Header.Get(characterHeader))
	if id == "" {
		id = strings.TrimSpace(request.URL.Query().Get("characterId"))
	}
	if id == "" {
		id = domain.DefaultCharacterID
	}
	if !uuidPattern.MatchString(strings.ToLower(id)) {
		return "", domain.NewRequestError(http.StatusBadRequest, "Invalid character id")
	}
	character, err := s.store.GetCharacter(id)
	if err != nil {
		return "", fmt.Errorf("api: get character: %w", err)
	}
	if character == nil {
		return "", domain.NewRequestError(http.StatusNotFound, "Character not found")
	}
	return character.ID, nil
}

func (s *Server) handleListCharacters(writer http.ResponseWriter) error {
	characters, err := s.plugins.ListCharacters()
	if err != nil {
		return fmt.Errorf("api: list characters: %w", err)
	}
	respondJSON(writer, http.StatusOK, map[string]any{"characters": characters})
	return nil
}

func (s *Server) handleCreateCharacter(writer http.ResponseWriter, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "name", "slug")
	if err != nil {
		return err
	}
	nameRaw, ok := object["name"]
	if !ok {
		return invalidRequest()
	}
	name, err := decodeString(nameRaw)
	if err != nil {
		return invalidRequest()
	}
	name = trimJS(name)
	if !stringWithin(name, 1, 40) {
		return invalidRequest()
	}
	slug := ""
	if slugRaw, present := object["slug"]; present {
		value, err := decodeString(slugRaw)
		if err != nil {
			return invalidRequest()
		}
		slug = trimJS(value)
		if slug != "" && !characterSlugPattern.MatchString(slug) {
			return invalidRequest()
		}
	}
	character, err := s.plugins.CreateCharacter(name, slug)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return domain.NewRequestError(http.StatusConflict, "Character slug already exists")
		}
		return fmt.Errorf("api: create character: %w", err)
	}
	respondJSON(writer, http.StatusCreated, character)
	return nil
}

var characterSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

func pluginActionError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pluginhost.ErrPluginBusy) {
		return domain.NewRequestError(http.StatusConflict, "插件正在处理通话或请求，请先结束再操作")
	}
	if errors.Is(err, pluginhost.ErrPluginNotInstalled) {
		return domain.NewRequestError(http.StatusNotFound, "该人物尚未安装这个插件")
	}
	var requestError *domain.RequestError
	if errors.As(err, &requestError) {
		return err
	}
	return fmt.Errorf("api: plugin operation: %w", err)
}

func (s *Server) respondCatalog(writer http.ResponseWriter, status int, characterID string) error {
	catalog, err := s.plugins.Catalog(characterID)
	if err != nil {
		return pluginActionError(err)
	}
	respondJSON(writer, status, catalog)
	return nil
}

func (s *Server) handleGetCharacterPlugins(writer http.ResponseWriter, characterID string) error {
	return s.respondCatalog(writer, http.StatusOK, characterID)
}

func (s *Server) handleInstallCharacterPlugin(writer http.ResponseWriter, characterID, pluginID string) error {
	if err := s.plugins.Install(characterID, pluginID); err != nil {
		return pluginActionError(err)
	}
	return s.respondCatalog(writer, http.StatusOK, characterID)
}

func (s *Server) handleSetCharacterPluginEnabled(writer http.ResponseWriter, request *http.Request, characterID, pluginID string) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "enabled")
	if err != nil {
		return err
	}
	enabledRaw, present := object["enabled"]
	if !present || len(object) != 1 {
		return invalidRequest()
	}
	enabled, err := decodeBool(enabledRaw)
	if err != nil {
		return invalidRequest()
	}
	if err := pluginActionError(s.plugins.SetEnabled(characterID, pluginID, enabled)); err != nil {
		return err
	}
	return s.respondCatalog(writer, http.StatusOK, characterID)
}

func (s *Server) handleUpdateCharacterPluginConfig(writer http.ResponseWriter, request *http.Request, characterID, pluginID string) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	object, err := decodeJSONObject(raw, "config")
	if err != nil {
		return err
	}
	configRaw, present := object["config"]
	if !present || len(object) != 1 {
		return invalidRequest()
	}
	var values map[string]any
	if err := json.Unmarshal(configRaw, &values); err != nil || values == nil {
		return invalidRequest()
	}
	if err := pluginActionError(s.plugins.UpdateConfig(characterID, pluginID, values)); err != nil {
		return err
	}
	return s.respondCatalog(writer, http.StatusOK, characterID)
}

func (s *Server) handleUninstallCharacterPlugin(writer http.ResponseWriter, characterID, pluginID string) error {
	if err := pluginActionError(s.plugins.Uninstall(characterID, pluginID)); err != nil {
		return err
	}
	return s.respondCatalog(writer, http.StatusOK, characterID)
}

func (s *Server) handleCharacterPluginLogs(writer http.ResponseWriter, request *http.Request, characterID, pluginID string) error {
	limit := 100
	if raw := strings.TrimSpace(request.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 300 {
			return invalidRequest()
		}
		limit = parsed
	}
	logs, err := s.plugins.Logs(characterID, pluginID, limit)
	if err != nil {
		return pluginActionError(err)
	}
	respondJSON(writer, http.StatusOK, map[string]any{"logs": logs})
	return nil
}


// pluginUIAssetTypes whitelists the file types a bundled plugin interface may
// ship. Anything else is refused so a package cannot turn the endpoint into a
// general purpose file reader.
var pluginUIAssetTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".webp":  "image/webp",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".woff2": "font/woff2",
	".ico":   "image/x-icon",
}

// handleCharacterPluginUI serves static assets of a declarative package's
// bundled web interface. The host renders it in a sandboxed iframe without
// same-origin privileges, so this endpoint never returns the host page.
func (s *Server) handleCharacterPluginUI(writer http.ResponseWriter, characterID, pluginID, rel string) error {
	dir, ui, err := s.plugins.PackageUIEntry(characterID, pluginID)
	if err != nil {
		return pluginActionError(err)
	}
	if ui == nil {
		return domain.NewRequestError(http.StatusNotFound, "该插件没有自带界面")
	}
	requested := strings.TrimSpace(rel)
	// Assets are addressed relative to the entry's own directory, so
	// `.../ui/app.css` maps to `<entry dir>/app.css` while the empty path keeps
	// resolving to the manifest entry. The package root (manifest, MCP sources)
	// therefore stays unreachable through this endpoint.
	base := dir
	if requested == "" {
		requested = ui.Entry
	} else {
		base = filepath.Dir(filepath.Join(dir, filepath.FromSlash(ui.Entry)))
	}
	clean := path.Clean("/" + requested)
	if clean == "/" || strings.HasPrefix(clean, "/../") {
		return domain.NewRequestError(http.StatusBadRequest, "Invalid interface path")
	}
	full := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return fmt.Errorf("api: resolve package dir: %w", err)
	}
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return fmt.Errorf("api: resolve interface file: %w", err)
	}
	if !strings.HasPrefix(fullAbs, baseAbs+string(os.PathSeparator)) {
		return domain.NewRequestError(http.StatusNotFound, "Interface file not found")
	}
	contentType, ok := pluginUIAssetTypes[strings.ToLower(filepath.Ext(fullAbs))]
	if !ok {
		return domain.NewRequestError(http.StatusUnsupportedMediaType, "Unsupported interface asset type")
	}
	raw, err := os.ReadFile(fullAbs)
	if err != nil {
		return domain.NewRequestError(http.StatusNotFound, "Interface file not found")
	}
	// ServeHTTP sets a global `X-Frame-Options: DENY`; this interface only ever
	// renders inside a sandboxed same-origin iframe, so that blanket denial is
	// dropped here and the frame-ancestors CSP below governs instead.
	writer.Header().Del("X-Frame-Options")
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	// A package interface is a self-contained document: the frame is sandboxed
	// with `allow-scripts` only, so an opaque origin already prevents it from
	// touching the host. Its own inline scripts and styles are part of the
	// shipped page, so the header CSP must allow them; remote code stays
	// blocked and only same-origin framing is permitted.
	writer.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'self'")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(raw)
	return nil
}
func (s *Server) routeCharacterAPI(writer http.ResponseWriter, request *http.Request, segments []string) (bool, error) {
	if len(segments) == 0 || segments[0] != "characters" {
		return false, nil
	}
	if len(segments) == 1 && request.Method == http.MethodGet {
		return true, s.handleListCharacters(writer)
	}
	if len(segments) == 3 && segments[2] == "plugins" && request.Method == http.MethodGet {
		return true, s.handleGetCharacterPlugins(writer, segments[1])
	}
	if len(segments) == 3 && segments[2] == "system-prompts" {
		switch request.Method {
		case http.MethodGet:
			return true, s.handleGetSystemPrompts(writer, segments[1])
		case http.MethodPut:
			return true, s.handlePutSystemPrompts(writer, request, segments[1])
		}
	}
	if len(segments) == 3 && segments[2] == "approvals" && request.Method == http.MethodGet {
		return true, s.handleListToolApprovals(writer, segments[1])
	}
	if len(segments) == 4 && segments[2] == "approvals" && request.Method == http.MethodPost {
		return true, s.handleDecideToolApproval(writer, request, segments[1], segments[3])
	}
	// len 5 is the bare `.../ui` form (or `.../ui/`), which the handler resolves
	// to the manifest entry; longer paths address one asset inside the package.
	if len(segments) >= 5 && segments[2] == "plugins" && segments[4] == "ui" && request.Method == http.MethodGet {
		return true, s.handleCharacterPluginUI(writer, segments[1], segments[3], strings.Join(segments[5:], "/"))
	}
	if len(segments) == 5 && segments[2] == "plugins" {
		characterID, pluginID, action := segments[1], segments[3], segments[4]
		switch {
		case action == "install" && request.Method == http.MethodPost:
			return true, s.handleInstallCharacterPlugin(writer, characterID, pluginID)
		case action == "enabled" && request.Method == http.MethodPut:
			return true, s.handleSetCharacterPluginEnabled(writer, request, characterID, pluginID)
		case action == "config" && request.Method == http.MethodPut:
			return true, s.handleUpdateCharacterPluginConfig(writer, request, characterID, pluginID)
		case action == "uninstall" && request.Method == http.MethodPost:
			return true, s.handleUninstallCharacterPlugin(writer, characterID, pluginID)
		case action == "logs" && request.Method == http.MethodGet:
			return true, s.handleCharacterPluginLogs(writer, request, characterID, pluginID)
		}
	}
	return false, nil
}
