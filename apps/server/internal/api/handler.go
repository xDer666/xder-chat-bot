package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

// responseRecorder captures the first status written while preserving Flush and
// Unwrap for SSE and http.ResponseController.
type responseRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func newResponseRecorder(writer http.ResponseWriter) *responseRecorder {
	return &responseRecorder{ResponseWriter: writer, status: http.StatusOK}
}

func (w *responseRecorder) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseRecorder) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *responseRecorder) FlushError() error {
	if flusher, ok := w.ResponseWriter.(interface{ FlushError() error }); ok {
		return flusher.FlushError()
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
		return nil
	}
	return fmt.Errorf("%w", http.ErrNotSupported)
}

func (w *responseRecorder) Flush() {
	_ = w.FlushError()
}

func (w *responseRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *responseRecorder) statusCode() int {
	return w.status
}

func isAPIPath(path string) bool {
	return path == domain.APIPrefix || strings.HasPrefix(path, domain.APIPrefix+"/")
}

func (s *Server) logInfo(event string, fields diagnostics.Fields) {
	if s == nil || s.diag == nil {
		return
	}
	defer func() { _ = recover() }()
	s.diag.Info(event, fields)
}

func (s *Server) logWarn(event string, fields diagnostics.Fields) {
	if s == nil || s.diag == nil {
		return
	}
	defer func() { _ = recover() }()
	s.diag.Warn(event, fields)
}

func (s *Server) logError(event string, fields diagnostics.Fields) {
	if s == nil || s.diag == nil {
		return
	}
	defer func() { _ = recover() }()
	s.diag.Error(event, fields)
}

func writeJSON(writer http.ResponseWriter, status int, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	header := writer.Header()
	header.Set("Content-Type", "application/json; charset=utf-8")
	header.Set("Content-Length", strconv.Itoa(len(payload)))
	writer.WriteHeader(status)
	_, err = writer.Write(payload)
	return err
}

func writeJSONError(writer http.ResponseWriter, status int, message string) error {
	return writeJSON(writer, status, domain.ErrorResponse{Error: message})
}

func respondJSON(writer http.ResponseWriter, status int, value any) {
	_ = writeJSON(writer, status, value)
}

func respondError(writer http.ResponseWriter, status int, message string) {
	_ = writeJSONError(writer, status, message)
}

func respondNotFound(writer http.ResponseWriter) {
	respondError(writer, http.StatusNotFound, "Not found")
}

// ServeHTTP enforces Host validation, common security headers, API cache and
// same-origin policies before routing. Diagnostics are best-effort and can
// never change a response.
func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	sequence := s.requestSeq.Add(1)
	requestID := fmt.Sprintf("req-%d", sequence)
	recorder := newResponseRecorder(writer)
	recorder.Header().Set("X-Content-Type-Options", "nosniff")
	recorder.Header().Set("X-Frame-Options", "DENY")
	apiPath := isAPIPath(request.URL.Path)
	if apiPath {
		recorder.Header().Set("Cache-Control", "no-store")
	}
	started := time.Now()
	active := false
	// The single defer logs before releasing Close's active-request wait and
	// also records closing-time 503 requests that never enter beginRequest.
	defer func() {
		if recovered := recover(); recovered != nil {
			panicError := fmt.Errorf("http handler panic: %v", recovered)
			s.logError("http.request_failed", diagnostics.Fields{
				"requestId":  requestID,
				"method":     request.Method,
				"path":       request.URL.Path,
				"statusCode": http.StatusInternalServerError,
				"error":      panicError,
			})
			if !recorder.wroteHeader {
				_ = writeJSONError(recorder, http.StatusInternalServerError, "Internal server error")
			}
		}
		if apiPath {
			s.logInfo("http.request", diagnostics.Fields{
				"requestId":  requestID,
				"method":     request.Method,
				"path":       request.URL.Path,
				"statusCode": recorder.statusCode(),
				"durationMs": elapsedMs(started),
			})
		}
		if active {
			s.endRequest()
		}
	}()

	if !s.beginRequest() {
		_ = writeJSONError(recorder, http.StatusServiceUnavailable, "Server is shutting down")
		return
	}
	active = true

	if err := validateHost(request.Host, s.allowLAN); err != nil {
		s.writeAPIError(recorder, request, requestID, err)
		return
	}
	if !apiPath {
		s.serveStatic(recorder, request)
		return
	}
	if err := validateSameOrigin(request); err != nil {
		s.writeAPIError(recorder, request, requestID, err)
		return
	}
	if err := s.routeAPI(recorder, request, requestID); err != nil {
		s.writeAPIError(recorder, request, requestID, err)
	}
}

func (s *Server) writeAPIError(writer *responseRecorder, request *http.Request, requestID string, err error) {
	fields := diagnostics.Fields{
		"requestId": requestID,
		"method":    request.Method,
		"path":      request.URL.Path,
	}
	var modelError *config.ModelConfigError
	if errors.As(err, &modelError) {
		fields["statusCode"] = http.StatusBadRequest
		fields["error"] = err
		s.logWarn("http.request_rejected", fields)
		if !writer.wroteHeader {
			_ = writeJSONError(writer, http.StatusBadRequest, modelError.Message)
		}
		return
	}
	var requestError *domain.RequestError
	if errors.As(err, &requestError) {
		status := requestError.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusInternalServerError
		}
		fields["statusCode"] = status
		fields["error"] = err
		s.logWarn("http.request_rejected", fields)
		if !writer.wroteHeader {
			_ = writeJSONError(writer, status, requestError.Message)
		}
		return
	}
	fields["statusCode"] = http.StatusInternalServerError
	fields["error"] = err
	s.logError("http.request_failed", fields)
	if !writer.wroteHeader {
		_ = writeJSONError(writer, http.StatusInternalServerError, "Internal server error")
	}
}
