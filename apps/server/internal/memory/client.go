package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sync"
	"time"

	"xder-chat-bot/server/internal/domain"
)

const (
	failureCooldown = 15 * time.Second
	defaultWriteTimeout = 5 * time.Second
	logRepeatInterval = 30 * time.Second
	maxHealthWait = time.Second
)

var _ domain.MemoryService = (*Client)(nil)

// Client is a concurrency-safe adapter for one memory service configuration.
type Client struct {
	settings     Settings
	logf         func(string)
	httpClient   *http.Client
	now          func() time.Time
	writeTimeout time.Duration

	stateMu          sync.Mutex
	cooldownUntil    time.Time
	lastFailureLogAt time.Time

	pendingMu     sync.Mutex
	pendingCond   *sync.Cond
	pendingWrites int
}

type clientOptions struct {
	httpClient   *http.Client
	now          func() time.Time
	writeTimeout time.Duration
}

// NewClient constructs a memory service client. logf may be nil; when supplied,
// it receives throttled failure messages.
func NewClient(settings Settings, logf func(string)) *Client {
	return newClient(settings, logf, clientOptions{})
}

func newClient(settings Settings, logf func(string), options clientOptions) *Client {
	httpClient := options.httpClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	now := options.now
	if now == nil {
		now = time.Now
	}
	writeTimeout := options.writeTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultWriteTimeout
	}
	client := &Client{
		settings:     settings,
		logf:         logf,
		httpClient:   httpClient,
		now:          now,
		writeTimeout: writeTimeout,
	}
	client.pendingCond = sync.NewCond(&client.pendingMu)
	return client
}

// Enabled reports whether the configured memory service should be contacted.
func (c *Client) Enabled() bool {
	return c.settings.Enabled
}

func (c *Client) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Client) inCooldown() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.nowTime().Before(c.cooldownUntil)
}

func (c *Client) clearCooldown() {
	c.stateMu.Lock()
	c.cooldownUntil = time.Time{}
	c.stateMu.Unlock()
}

func (c *Client) noteFailure(err error) {
	now := c.nowTime()
	c.stateMu.Lock()
	c.cooldownUntil = now.Add(failureCooldown)
	shouldLog := c.lastFailureLogAt.IsZero() || now.Sub(c.lastFailureLogAt) >= logRepeatInterval
	if shouldLog {
		c.lastFailureLogAt = now
	}
	c.stateMu.Unlock()
	if !shouldLog || c.logf == nil {
		return
	}

	reason := "request failed"
	if err != nil {
		if isTimeoutError(err) {
			reason = "timeout"
		} else if message := err.Error(); message != "" {
			reason = message
		}
	}
	c.logf(fmt.Sprintf("[memory] memory service unavailable; continuing without memory (%s)", reason))
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// durationMillis mirrors the legacy tenth-of-a-millisecond rounding.
func (c *Client) durationMillis(started time.Time) float64 {
	return math.Round(c.nowTime().Sub(started).Seconds()*10000) / 10
}

type recallRequestPayload struct {
	JSONRPC string       `json:"jsonrpc"`
	ID      int          `json:"id"`
	Method  string       `json:"method"`
	Params  recallParams `json:"params"`
}

type recallParams struct {
	Name      string          `json:"name"`
	Arguments recallArguments `json:"arguments"`
}

type recallArguments struct {
	Query            string   `json:"query"`
	Mode             string   `json:"mode"`
	Limit            int      `json:"limit"`
	Tags             []string `json:"tags"`
	MaxResponseChars int      `json:"max_response_chars"`
}

// Recall is the text-only wrapper around RecallDetailed. Service failures and
// internal timeouts degrade to an empty string, while cancellation from ctx is
// returned to the caller.
func (c *Client) Recall(ctx context.Context, sessionID, query string) (string, error) {
	result, err := c.RecallDetailed(ctx, sessionID, query)
	return result.Text, err
}

// RecallDetailed performs a bounded hybrid search through MCP and reports the
// diagnostic status, duration, HTTP status, and failure detail. Normal service
// failures return a nil error with Error populated. A canceled caller context
// is returned as an error, does not open the breaker, and is never swallowed.
func (c *Client) RecallDetailed(ctx context.Context, sessionID, query string) (domain.MemoryRecallResult, error) {
	if !c.Enabled() {
		return domain.MemoryRecallResult{Status: domain.MemoryRecallDisabled}, nil
	}
	text := trimECMAScriptSpace(query)
	if sessionID == "" || text == "" {
		return domain.MemoryRecallResult{Status: domain.MemoryRecallEmptyQuery}, nil
	}
	if c.inCooldown() {
		return domain.MemoryRecallResult{Status: domain.MemoryRecallCooldown}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	started := c.nowTime()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return domain.MemoryRecallResult{
			Status:     domain.MemoryRecallFailed,
			DurationMs: c.durationMillis(started),
			Error:      ctxErr,
		}, ctxErr
	}

	requestCtx, cancel := context.WithTimeout(ctx, time.Duration(c.settings.TimeoutMs)*time.Millisecond)
	defer cancel()
	memoryText, httpStatus, err := c.recallRequest(requestCtx, sessionID, text)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.MemoryRecallResult{
				Status:     domain.MemoryRecallFailed,
				DurationMs: c.durationMillis(started),
				HTTPStatus: httpStatus,
				Error:      ctxErr,
			}, ctxErr
		}
		c.noteFailure(err)
		return domain.MemoryRecallResult{
			Status:     domain.MemoryRecallFailed,
			DurationMs: c.durationMillis(started),
			HTTPStatus: httpStatus,
			Error:      err,
		}, nil
	}
	// Any successful HTTP response clears the breaker, even when the tool
	// returned no memories or a JSON-RPC/tool error block.
	c.clearCooldown()
	if memoryText == "" {
		return domain.MemoryRecallResult{
			Status:     domain.MemoryRecallEmpty,
			DurationMs: c.durationMillis(started),
			HTTPStatus: httpStatus,
		}, nil
	}
	return domain.MemoryRecallResult{
		Text:       wrapRecall(memoryText, c.settings.MaxChars),
		Status:     domain.MemoryRecallHit,
		DurationMs: c.durationMillis(started),
		HTTPStatus: httpStatus,
	}, nil
}

func (c *Client) recallRequest(ctx context.Context, sessionID, query string) (string, *int, error) {
	requestPayload := recallRequestPayload{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params: recallParams{
			Name: "memory_search",
			Arguments: recallArguments{
				Query:            query,
				Mode:             "hybrid",
				Limit:            c.settings.MaxResults,
				Tags:             []string{MemorySessionTag(sessionID)},
				MaxResponseChars: c.settings.MaxChars,
			},
		},
	}
	body, err := json.Marshal(requestPayload)
	if err != nil {
		return "", nil, fmt.Errorf("encode memory search request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.settings.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client().Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	statusCode := resp.StatusCode
	httpStatus := &statusCode
	if !isHTTPSuccess(resp.StatusCode) {
		return "", httpStatus, fmt.Errorf("memory search HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", httpStatus, fmt.Errorf("read memory search response: %w", err)
	}
	var responsePayload any
	if err := json.Unmarshal(data, &responsePayload); err != nil {
		return "", httpStatus, fmt.Errorf("decode memory search response: %w", err)
	}
	return memoryResultText(responsePayload), httpStatus, nil
}

type memoryWriteMetadata struct {
	Source              string   `json:"source"`
	SessionID           string   `json:"session_id"`
	UserMessageID       string   `json:"user_message_id"`
	AssistantMessageIDs []string `json:"assistant_message_ids"`
	CreatedAt           string   `json:"created_at"`
}

type memoryWritePayload struct {
	Content        string              `json:"content"`
	Tags           []string            `json:"tags"`
	MemoryType     string              `json:"memory_type"`
	Metadata       memoryWriteMetadata `json:"metadata"`
	ConversationID string              `json:"conversation_id"`
}

// Remember is the boolean wrapper around RememberDetailed.
func (c *Client) Remember(turn domain.RememberedTurn) (bool, error) {
	result, err := c.RememberDetailed(turn)
	return result.OK, err
}

// RememberDetailed stores a completed turn and reports the richer write
// result. Handled network, timeout, HTTP, and response-shape failures populate
// result.Error with status "failed" and return a nil error. Disabled clients
// and turns with empty assistant text are not sent and have zero duration.
// Every attempted write is registered so Shutdown waits for its completion.
func (c *Client) RememberDetailed(turn domain.RememberedTurn) (domain.MemoryWriteResult, error) {
	if !c.Enabled() {
		return domain.MemoryWriteResult{OK: false, Status: "disabled"}, nil
	}
	if trimECMAScriptSpace(turn.AssistantText) == "" {
		return domain.MemoryWriteResult{OK: false, Status: "empty"}, nil
	}
	// Snapshot caller-owned data so later mutation cannot race with the write.
	turn.AssistantMessageIDs = append(make([]string, 0, len(turn.AssistantMessageIDs)), turn.AssistantMessageIDs...)

	started := c.nowTime()
	c.beginWrite()
	defer c.endWrite()

	ctx, cancel := context.WithTimeout(context.Background(), c.writeTimeout)
	defer cancel()
	contentHash, httpStatus, err := c.storeTurn(ctx, turn)
	if err != nil {
		c.noteFailure(err)
		return domain.MemoryWriteResult{
			OK:         false,
			Status:     "failed",
			DurationMs: c.durationMillis(started),
			HTTPStatus: httpStatus,
			Error:      err,
		}, nil
	}
	c.clearCooldown()
	return domain.MemoryWriteResult{
		OK:          true,
		Status:      "stored",
		DurationMs:  c.durationMillis(started),
		HTTPStatus:  httpStatus,
		ContentHash: contentHash,
	}, nil
}

func (c *Client) storeTurn(ctx context.Context, turn domain.RememberedTurn) (string, *int, error) {
	firstMessageID := turn.UserMessageID
	if len(turn.AssistantMessageIDs) > 0 {
		firstMessageID = turn.AssistantMessageIDs[0]
	}
	requestPayload := memoryWritePayload{
		Content: FormatMemoryTurn(turn),
		Tags: []string{
			MemorySessionTag(turn.SessionID),
			MemoryKindTag,
			"xder:turn:" + firstMessageID,
		},
		MemoryType: "observation",
		Metadata: memoryWriteMetadata{
			Source:              "xder-chat-bot",
			SessionID:           turn.SessionID,
			UserMessageID:       turn.UserMessageID,
			AssistantMessageIDs: turn.AssistantMessageIDs,
			CreatedAt:           turn.CreatedAt,
		},
		ConversationID: "xder-session:" + turn.SessionID,
	}
	body, err := json.Marshal(requestPayload)
	if err != nil {
		return "", nil, fmt.Errorf("encode memory store request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.settings.URL+"/api/memories", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client().Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	statusCode := resp.StatusCode
	httpStatus := &statusCode
	if !isHTTPSuccess(resp.StatusCode) {
		return "", httpStatus, fmt.Errorf("memory store HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", httpStatus, fmt.Errorf("read memory store response: %w", err)
	}
	var responsePayload any
	if err := json.Unmarshal(data, &responsePayload); err != nil {
		return "", httpStatus, fmt.Errorf("decode memory store response: %w", err)
	}
	object, ok := responsePayload.(map[string]any)
	if !ok {
		return "", httpStatus, errors.New("memory store was not accepted")
	}
	success, ok := object["success"].(bool)
	if !ok || !success {
		return "", httpStatus, errors.New("memory store was not accepted")
	}
	contentHash, _ := object["content_hash"].(string)
	return contentHash, httpStatus, nil
}

// Status probes memory health with at most min(TimeoutMs, 1s) of waiting.
// Unlike recall, a failed health probe does not open the recall breaker.
func (c *Client) Status(ctx context.Context) domain.MemoryStatus {
	status := domain.MemoryStatus{
		Enabled:   c.Enabled(),
		Available: false,
		URL:       c.settings.URL,
	}
	if !status.Enabled {
		return status
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutMs := c.settings.TimeoutMs
	if timeoutMs > int(maxHealthWait/time.Millisecond) {
		timeoutMs = int(maxHealthWait / time.Millisecond)
	}
	requestCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, c.settings.URL+"/api/health", nil)
	if err != nil {
		return status
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return status
	}
	defer resp.Body.Close()
	if isHTTPSuccess(resp.StatusCode) {
		c.clearCooldown()
		status.Available = true
	}
	return status
}

func (c *Client) client() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return http.DefaultClient
}

func isHTTPSuccess(statusCode int) bool {
	return statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
}

func (c *Client) beginWrite() {
	c.pendingMu.Lock()
	if c.pendingCond == nil {
		c.pendingCond = sync.NewCond(&c.pendingMu)
	}
	c.pendingWrites++
	c.pendingMu.Unlock()
}

func (c *Client) endWrite() {
	c.pendingMu.Lock()
	c.pendingWrites--
	if c.pendingWrites == 0 && c.pendingCond != nil {
		c.pendingCond.Broadcast()
	}
	c.pendingMu.Unlock()
}

// Shutdown waits until every registered write has completed. It does not
// cancel writes or introduce a global cancellation path.
func (c *Client) Shutdown() {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if c.pendingCond == nil {
		c.pendingCond = sync.NewCond(&c.pendingMu)
	}
	for c.pendingWrites > 0 {
		c.pendingCond.Wait()
	}
}
