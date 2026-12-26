package api

import (
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
)

func (s *Server) serveStatic(writer *responseRecorder, request *http.Request) {
	if s.staticRoot == nil {
		respondNotFound(writer)
		return
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		respondNotFound(writer)
		return
	}
	path := request.URL.Path
	if path == "" {
		respondNotFound(writer)
		return
	}
	if path == "/" {
		s.serveIndex(writer, request)
		return
	}
	relative := strings.TrimPrefix(path, "/")
	if relative == "" || strings.HasSuffix(path, "/") || strings.ContainsRune(relative, '\\') || !fs.ValidPath(relative) {
		s.staticFallbackOrNotFound(writer, request)
		return
	}
	file, err := s.staticRoot.Open(filepath.FromSlash(relative))
	if err != nil {
		s.staticFallbackOrNotFound(writer, request)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		s.staticFallbackOrNotFound(writer, request)
		return
	}
	if strings.EqualFold(relative, "index.html") {
		writer.Header().Set("Cache-Control", "no-store")
	}
	http.ServeContent(writer, request, info.Name(), info.ModTime(), file)
}

func (s *Server) serveIndex(writer *responseRecorder, request *http.Request) {
	if s.staticRoot == nil {
		respondNotFound(writer)
		return
	}
	file, err := s.staticRoot.Open("index.html")
	if err != nil {
		respondNotFound(writer)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		respondNotFound(writer)
		return
	}
	header := writer.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(writer, request, "index.html", info.ModTime(), file)
}

func (s *Server) staticFallbackOrNotFound(writer *responseRecorder, request *http.Request) {
	path := request.URL.Path
	accept := strings.ToLower(strings.Join(request.Header.Values("Accept"), ","))
	excluded := path == "/api" ||
		strings.HasPrefix(path, "/api/") ||
		path == "/assets" ||
		strings.HasPrefix(path, "/assets/")
	if request.Method == http.MethodGet && !excluded && strings.Contains(accept, "text/html") {
		s.serveIndex(writer, request)
		return
	}
	respondNotFound(writer)
}
