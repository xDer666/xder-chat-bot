package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

// live2dAPIPrefix is the read-only Live2D asset surface under domain.APIPrefix.
//
// The browser cannot read %LOCALAPPDATA%, and the bundled model is not
// redistributable, so the model folder is mapped to HTTP at runtime instead of
// being copied into the frontend bundle. Nothing here writes, and the only
// data that can be read is the live2d directory inside the data directory.
const live2dAPIPrefix = "/live2d"

const (
	live2dDirName         = "live2d"
	live2dModelsDirName   = "models"
	live2dRuntimeDirName  = "runtime"
	live2dDescriptorTail  = ".descriptor.json"
	live2dDefaultModelVar = "XDER_LIVE2D_MODEL"
)

// live2DAssetTypes is the whole extension whitelist of the asset route. Model
// files are the only thing this route serves, so a request for anything else
// (scripts, HTML, executables, archives) is a 404 rather than a guess.
var live2DAssetTypes = map[string]string{
	".json": "application/json; charset=utf-8",
	".moc3": "application/octet-stream",
	".png":  "image/png",
	".webp": "image/webp",
	".jpg":  "image/jpeg",
	".wav":  "audio/wav",
	".mp3":  "audio/mpeg",
}

// live2DRuntimeAssets maps the three fixed public script names to their file in
// <data-dir>/live2d/runtime. The Cubism Core and pixi runtime scripts are
// served by exact name instead of by extension: that keeps ".js" out of
// live2DAssetTypes, so the asset route can never hand out a script, while the
// frontend still loads the local copy before falling back to the CDN.
var live2DRuntimeAssets = map[string]string{
	"live2dcubismcore.min.js": "live2dcubismcore.min.js",
	"pixi.min.js":             "pixi.min.js",
	"cubism4.min.js":          "cubism4.min.js",
}

// live2dAssetCache is the cache policy for model files and runtime scripts.
//
// They are static files keyed by path and never rewritten in place: a new
// model arrives as a new descriptor/folder and a runtime upgrade as a new
// file name, so a one-year immutable is safe and stops the chat page from
// re-downloading ~12 MB every time it opens. The descriptor endpoint is the
// one exception and stays no-store, because it reflects the current model.
const live2dAssetCache = "public, max-age=31536000, immutable"

// errLive2DMissing marks "no such file" so callers answer 404 without leaking
// which part of the path was wrong.
var errLive2DMissing = errors.New("live2d: not found")

// live2DDir is the only directory this surface reads from.
func (s *Server) live2DDir() string {
	return filepath.Join(s.dataDir, live2dDirName)
}

// serveLive2D answers GET/HEAD /api/v1/live2d/... . It never writes, never
// lists a directory and never follows a path outside the live2d directory.
func (s *Server) serveLive2D(writer *responseRecorder, request *http.Request) {
	segments, folder, err := live2DSegments(request)
	if err != nil {
		respondNotFound(writer)
		return
	}
	if folder {
		// packages/live2d-stage probes the model folder (HEAD on rootPath) before
		// loading, and tolerates a 404 there. Answering "exists, nothing to send"
		// keeps a spurious 404 out of the browser console on every chat page
		// load, and still means the model folder is really gone when it 404s.
		if s.live2DFolderExists(segments) {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		respondNotFound(writer)
		return
	}
	switch {
	case len(segments) == 1 && segments[0] == "descriptor":
		s.serveLive2DDescriptor(writer)
	case len(segments) == 2 && segments[0] == live2dRuntimeDirName:
		s.serveLive2DRuntimeScript(writer, request, segments[1])
	default:
		s.serveLive2DAsset(writer, request, segments)
	}
}

// live2DSegments splits and validates the path below /api/v1/live2d.
//
// Escaped paths are split before unescaping so an encoded separator cannot
// smuggle a second segment past the validator; every segment must decode to a
// plain name, which rules out ".", "..", separators and NUL. A single trailing
// slash means the request addresses a folder, not a file.
func live2DSegments(request *http.Request) (segments []string, folder bool, err error) {
	prefix := domain.APIPrefix + live2dAPIPrefix + "/"
	escaped := request.URL.EscapedPath()
	if !strings.HasPrefix(escaped, prefix) {
		return nil, false, errLive2DMissing
	}
	parts := strings.Split(strings.TrimPrefix(escaped, prefix), "/")
	if last := parts[len(parts)-1]; last == "" {
		folder = true
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return nil, false, errLive2DMissing
	}
	segments = make([]string, 0, len(parts))
	for _, part := range parts {
		decoded, err := url.PathUnescape(part)
		if err != nil || decoded == "" || decoded == "." || decoded == ".." ||
			strings.ContainsAny(decoded, "/\\") || strings.ContainsRune(decoded, 0) {
			return nil, false, errLive2DMissing
		}
		segments = append(segments, decoded)
	}
	return segments, folder, nil
}

// live2DFolderExists reports whether segments name an existing directory inside
// the live2d directory. It answers about existence only: nothing is listed.
func (s *Server) live2DFolderExists(segments []string) bool {
	relative := path.Clean(strings.Join(segments, "/"))
	if relative == "." || relative == ".." || strings.HasPrefix(relative, "../") {
		return false
	}
	base, err := filepath.Abs(s.live2DDir())
	if err != nil {
		return false
	}
	cleaned, err := live2DContainedRelative(base, relative)
	if err != nil {
		return false
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Stat(filepath.FromSlash(cleaned))
	return err == nil && info != nil && info.IsDir()
}

// serveLive2DAsset serves one whitelisted model file.
func (s *Server) serveLive2DAsset(writer *responseRecorder, request *http.Request, segments []string) {
	relative := path.Clean(strings.Join(segments, "/"))
	if relative == "." || relative == ".." || strings.HasPrefix(relative, "../") {
		respondNotFound(writer)
		return
	}
	contentType, allowed := live2DAssetTypes[strings.ToLower(path.Ext(relative))]
	if !allowed {
		respondNotFound(writer)
		return
	}
	file, info, err := s.openLive2DFile(relative)
	if err != nil {
		respondNotFound(writer)
		return
	}
	defer file.Close()
	header := writer.Header()
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", live2dAssetCache)
	header.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(writer, request, info.Name(), info.ModTime(), file)
}

// serveLive2DRuntimeScript serves one of the three known runtime scripts.
func (s *Server) serveLive2DRuntimeScript(writer *responseRecorder, request *http.Request, name string) {
	fileName, known := live2DRuntimeAssets[name]
	if !known {
		respondNotFound(writer)
		return
	}
	file, info, err := s.openLive2DFile(path.Join(live2dRuntimeDirName, fileName))
	if err != nil {
		respondNotFound(writer)
		return
	}
	defer file.Close()
	header := writer.Header()
	header.Set("Content-Type", "text/javascript; charset=utf-8")
	header.Set("Cache-Control", live2dAssetCache)
	header.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(writer, request, info.Name(), info.ModTime(), file)
}

// openLive2DFile opens a file below the live2d directory.
//
// Two independent guards: the resolved absolute path must stay inside the
// live2d directory, and os.Root refuses anything that would escape it (a
// symlink or junction pointing outside included).
func (s *Server) openLive2DFile(relative string) (*os.File, fs.FileInfo, error) {
	base, err := filepath.Abs(s.live2DDir())
	if err != nil {
		return nil, nil, errLive2DMissing
	}
	cleaned, err := live2DContainedRelative(base, relative)
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, nil, errLive2DMissing
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(cleaned))
	if err != nil {
		return nil, nil, errLive2DMissing
	}
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		file.Close()
		return nil, nil, errLive2DMissing
	}
	return file, info, nil
}

// live2DContainedRelative cleans relative and proves that base+relative still
// resolves below base. It is the textual half of the traversal defence; os.Root
// is the structural half. The cleaned value is what gets opened.
func live2DContainedRelative(base, relative string) (string, error) {
	cleaned := path.Clean(strings.TrimPrefix(filepath.ToSlash(relative), "/"))
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errLive2DMissing
	}
	target := filepath.Clean(filepath.Join(base, filepath.FromSlash(cleaned)))
	prefix := strings.TrimSuffix(base, string(filepath.Separator)) + string(filepath.Separator)
	if !strings.HasPrefix(strings.ToLower(target), strings.ToLower(prefix)) {
		return "", errLive2DMissing
	}
	return cleaned, nil
}

// serveLive2DDescriptor returns the descriptor of the current model, with
// rootPath rewritten to the HTTP base the browser can actually fetch.
func (s *Server) serveLive2DDescriptor(writer *responseRecorder) {
	directory := filepath.Join(s.live2DDir(), live2dModelsDirName)
	name, err := live2DDescriptorName(directory)
	if err != nil {
		respondError(writer, http.StatusNotFound, "未找到 Live2D 模型描述文件：请把 <模型>.descriptor.json 放到 "+directory+" 目录。")
		return
	}
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil {
		respondError(writer, http.StatusNotFound, "读取 Live2D 模型描述文件失败："+name+"。")
		return
	}
	var descriptor map[string]json.RawMessage
	if err := json.Unmarshal(raw, &descriptor); err != nil || descriptor == nil {
		respondError(writer, http.StatusInternalServerError, "Live2D 模型描述文件不是合法的 JSON 对象："+name+"。")
		return
	}
	var rootPath string
	if value, present := descriptor["rootPath"]; present {
		_ = json.Unmarshal(value, &rootPath)
	}
	base, err := s.live2DServeBase(rootPath)
	if err != nil {
		respondError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	encoded, err := json.Marshal(base)
	if err != nil {
		respondError(writer, http.StatusInternalServerError, "Live2D 模型描述文件无法序列化："+name+"。")
		return
	}
	descriptor["rootPath"] = encoded
	// 描述文件反映「当前默认模型」，会随使用者更换模型而变化，所以不能长缓存。
	writer.Header().Set("Cache-Control", "no-store")
	respondJSON(writer, http.StatusOK, descriptor)
}


// live2DChosenModel 读 <live2d>/current.json 里用户选中的模型 id；没有或读不出时返回空串。
func live2DChosenModel(directory string) string {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(directory), live2dCurrentFileName))
	if err != nil {
		return ""
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

// live2DDescriptorName picks the descriptor the page loads: XDER_LIVE2D_MODEL
// wins, then default.descriptor.json, then the first file in name order. The
// order is fixed so adding a second model never silently swaps the avatar.
func live2DDescriptorName(directory string) (string, error) {
	// 用户在插件设置里选过的模型优先于环境变量：换模型不该需要重启进程。
	if chosen := live2DChosenModel(directory); chosen != "" {
		name := chosen + live2dDescriptorTail
		if info, err := os.Stat(filepath.Join(directory, name)); err == nil && !info.IsDir() {
			return name, nil
		}
	}
	if wanted := strings.TrimSpace(os.Getenv(live2dDefaultModelVar)); wanted != "" {
		name := wanted
		if !strings.HasSuffix(strings.ToLower(name), live2dDescriptorTail) {
			name += live2dDescriptorTail
		}
		if strings.ContainsAny(name, "/\\") {
			return "", errLive2DMissing
		}
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil || info.IsDir() {
			return "", errLive2DMissing
		}
		return name, nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", errLive2DMissing
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), live2dDescriptorTail) {
			continue
		}
		names = append(names, entry.Name())
	}
	if len(names) == 0 {
		return "", errLive2DMissing
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "default"+live2dDescriptorTail {
			return name, nil
		}
	}
	return names[0], nil
}

// live2DServeBase turns the descriptor rootPath into the URL base the browser
// fetches model files from.
//
// The descriptor keeps rootPath relative to the live2d directory (for example
// "models/dafeiyu"), because only this server knows its data directory and the
// host/port/scheme the page happens to use. Rewriting it here keeps the
// response same-origin and portable between localhost, a LAN address and
// HTTPS, and it is the field packages/live2d-stage resolves first.
func (s *Server) live2DServeBase(rawRootPath string) (string, error) {
	trimmed := strings.TrimSpace(expandLive2DEnv(rawRootPath))
	if trimmed == "" {
		return "", errors.New("Live2D 模型描述文件缺少 rootPath：请填写相对 live2d 目录的模型路径，例如 \"models/dafeiyu\"。")
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		return ensureLive2DTrailingSlash(trimmed), nil
	}
	base, err := filepath.Abs(s.live2DDir())
	if err != nil {
		return "", errLive2DMissing
	}
	relative := strings.ReplaceAll(trimmed, "\\", "/")
	if filepath.IsAbs(trimmed) || isWindowsDrivePath(trimmed) {
		absolute, err := filepath.Abs(trimmed)
		if err != nil {
			return "", errLive2DMissing
		}
		inside, ok := live2DRelativeWithin(base, absolute)
		if !ok {
			return "", errors.New("Live2D 模型描述文件的 rootPath 是本机路径且不在 live2d 目录内：浏览器读不到磁盘，请改成相对 live2d 目录的路径，例如 \"models/dafeiyu\"。")
		}
		relative = inside
	}
	cleaned := path.Clean("/" + strings.TrimPrefix(relative, "/"))
	if cleaned == "/" {
		return "", errors.New("Live2D 模型描述文件的 rootPath 指向 live2d 目录本身：请填写具体模型目录，例如 \"models/dafeiyu\"。")
	}
	segments := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	for index, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return "", errLive2DMissing
		}
		segments[index] = url.PathEscape(segment)
	}
	return domain.APIPrefix + live2dAPIPrefix + "/" + strings.Join(segments, "/") + "/", nil
}

// live2DRelativeWithin reports absolute as a slash-separated path below base.
func live2DRelativeWithin(base, absolute string) (string, bool) {
	relative, err := filepath.Rel(base, absolute)
	if err != nil {
		return "", false
	}
	relative = filepath.ToSlash(relative)
	if relative == "." || relative == "" || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", false
	}
	return relative, true
}

func isWindowsDrivePath(value string) bool {
	return len(value) >= 3 && (value[1] == ':' && (value[2] == '\\' || value[2] == '/'))
}

// expandLive2DEnv expands the %NAME% form used in Windows-style paths so an
// old descriptor still resolves instead of being mistaken for a relative path.
func expandLive2DEnv(value string) string {
	if !strings.Contains(value, "%") {
		return value
	}
	var builder strings.Builder
	for index := 0; index < len(value); {
		if value[index] != '%' {
			builder.WriteByte(value[index])
			index++
			continue
		}
		end := strings.IndexByte(value[index+1:], '%')
		if end < 0 {
			builder.WriteString(value[index:])
			break
		}
		name := value[index+1 : index+1+end]
		resolved, ok := os.LookupEnv(name)
		if !ok || name == "" {
			builder.WriteString(value[index : index+end+2])
		} else {
			builder.WriteString(resolved)
		}
		index += end + 2
	}
	return builder.String()
}

func ensureLive2DTrailingSlash(value string) string {
	if strings.HasSuffix(value, "/") {
		return value
	}
	return value + "/"
}

// isLive2DRoute reports whether segments address the Live2D asset surface.
//
// It is the only route family whose depth varies, because model folders nest
// arbitrarily deep (Animation/<motion>.motion3.json, textures-2048/*.png).
// Dot segments and backslashes are refused here so the handler never sees
// them, and only GET/HEAD are accepted.
func isLive2DRoute(method string, segments []string) bool {
	if len(segments) < 2 || segments[0] != strings.TrimPrefix(live2dAPIPrefix, "/") {
		return false
	}
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	rest := segments[1:]
	folder := false
	if last := rest[len(rest)-1]; last == "" {
		folder = true
		rest = rest[:len(rest)-1]
	}
	if len(rest) == 0 {
		return false
	}
	for _, segment := range rest {
		if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, "\\") {
			return false
		}
	}
	if folder {
		// Only a model folder may be addressed with a trailing slash; the two
		// named endpoints are exact paths.
		return rest[0] != "descriptor" && rest[0] != live2dRuntimeDirName
	}
	if rest[0] == "descriptor" {
		return len(rest) == 1
	}
	if rest[0] == live2dRuntimeDirName {
		return len(rest) == 2
	}
	return true
}
