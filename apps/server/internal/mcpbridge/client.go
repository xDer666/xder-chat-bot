package mcpbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig is one user-configured local stdio MCP server. Environment is
// explicit allow-list data, not the host process environment.
type ServerConfig struct {
	Name     string            `json:"name"`
	Disabled bool              `json:"disabled,omitempty"`
	Command  string            `json:"command"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Client struct {
	config    ServerConfig
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	responses chan json.RawMessage
	readErr   chan error
	exited    chan struct{}
	mu        sync.Mutex
	nextID    int
	closed    atomic.Bool
	closeOnce sync.Once
	done      chan struct{}
}

func minimalEnvironment(extra map[string]string) []string {
	keys := []string{"PATH", "Path", "PATHEXT", "SystemRoot", "SYSTEMROOT", "COMSPEC", "ComSpec", "TEMP", "TMP", "USERPROFILE", "HOME", "APPDATA", "LOCALAPPDATA"}
	seen := map[string]bool{}
	var env []string
	for _, key := range keys {
		lower := strings.ToLower(key)
		if seen[lower] {
			continue
		}
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
			seen[lower] = true
		}
	}
	for key, value := range extra {
		lower := strings.ToLower(key)
		if seen[lower] {
			for i, entry := range env {
				if strings.HasPrefix(strings.ToLower(entry), lower+"=") {
					env[i] = key + "=" + value
					break
				}
			}
			continue
		}
		env = append(env, key+"="+value)
		seen[lower] = true
	}
	return env
}

// StartClient launches one stdio MCP server and completes initialize/initialized.
func StartClient(ctx context.Context, cfg ServerConfig) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Command) == "" {
		return nil, errors.New("MCP server command is empty")
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = cfg.Cwd
	cmd.Env = minimalEnvironment(cfg.Env)
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("open stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start MCP server: %w", err)
	}
	c := &Client{config: cfg, cmd: cmd, stdin: stdin, responses: make(chan json.RawMessage, 64), readErr: make(chan error, 1), exited: make(chan struct{}), done: make(chan struct{})}
	go c.readLoop(stdout)
	initCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	result, err := c.request(initCtx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "xder-chat-bot", "version": "1.0.0"},
	})
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = result
	if err := c.notify("notifications/initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) readLoop(stdout io.ReadCloser) {
	defer func() {
		_ = stdout.Close()
		close(c.responses)
		_ = c.cmd.Wait()
		close(c.exited)
	}()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		copyLine := append([]byte(nil), line...)
		select {
		case c.responses <- copyLine:
		case <-c.done:
			return
		}
	}
	err := scanner.Err()
	if err == nil {
		err = errors.New("MCP server closed stdout")
	}
	select {
	case c.readErr <- err:
	default:
	}
}

func (c *Client) write(payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = c.stdin.Write(data)
	return err
}

func (c *Client) notify(method string, params any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return errors.New("MCP client is closed")
	}
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil, errors.New("MCP client is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.nextID++
	id := c.nextID
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, fmt.Errorf("write MCP request: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			// A single timed-out/cancelled request must not tear down the shared MCP
			// process. The response reader remains alive and will discard a late
			// response by request id on the next call; Close is the lifecycle stop.
			return nil, ctx.Err()
		case <-c.done:
			return nil, errors.New("MCP client is closed")
		case line, ok := <-c.responses:
			if !ok {
				select {
				case err := <-c.readErr:
					return nil, err
				default:
					return nil, errors.New("MCP server closed stdout")
				}
			}
			var envelope struct {
				ID     json.RawMessage `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if json.Unmarshal(line, &envelope) != nil {
				continue
			}
			if len(envelope.ID) == 0 || string(envelope.ID) == "null" {
				continue
			}
			var responseID int
			if json.Unmarshal(envelope.ID, &responseID) != nil || responseID != id {
				continue
			}
			if envelope.Error != nil {
				return nil, fmt.Errorf("MCP error %d: %s", envelope.Error.Code, envelope.Error.Message)
			}
			return envelope.Result, nil
		}
	}
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	var closeErr error
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.done != nil {
			close(c.done)
		}
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				closeErr = err
			}
		}
	})
	if c.exited != nil {
		select {
		case <-c.exited:
		case <-time.After(5 * time.Second):
			if closeErr == nil {
				closeErr = errors.New("timed out waiting for MCP server to exit")
			}
		}
	}
	return closeErr
}

func (c *Client) ListTools(ctx context.Context) ([]MCPTool, error) {
	var out []MCPTool
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var result struct {
			Tools      []MCPTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("decode tools/list: %w", err)
		}
		out = append(out, result.Tools...)
		if result.NextCursor == "" {
			return out, nil
		}
		cursor = result.NextCursor
	}
	return nil, errors.New("tools/list pagination limit exceeded")
}

func (c *Client) CallTool(ctx context.Context, name string, arguments json.RawMessage) (string, error) {
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	raw, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		return "", err
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("decode tools/call result: %w", err)
	}
	var parts []string
	for _, item := range result.Content {
		switch item.Type {
		case "text":
			if item.Text != "" {
				parts = append(parts, item.Text)
			}
		default:
			if item.Type != "" {
				parts = append(parts, "["+item.Type+" content omitted]")
			}
		}
	}
	if len(parts) == 0 && len(result.StructuredContent) > 0 && string(result.StructuredContent) != "null" {
		parts = append(parts, string(result.StructuredContent))
	}
	text := strings.Join(parts, "\n")
	if result.IsError {
		return "", errors.New(text)
	}
	return text, nil
}
