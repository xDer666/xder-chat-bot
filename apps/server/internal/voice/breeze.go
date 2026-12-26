package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"xder-chat-bot/server/internal/domain"
)

const (
	breezeStartupTimeout = 120 * time.Second
	breezeLoadTimeout    = 120 * time.Second
	breezeHealthTimeout  = 1200 * time.Millisecond
	breezePollInterval   = 350 * time.Millisecond
	breezeShutdownGrace  = 3 * time.Second
	breezeShutdownReap   = time.Second
)

var errBreezeShutdown = errors.New("Breeze-TTS 已关闭")

// BreezeOptions configures the local Breeze-TTS child process.
type BreezeOptions struct {
	ServerExe string
	Model     string
	VoicesDir string
	LogFile   string
}

type breezeHealth struct {
	Status     string `json:"status"`
	SampleRate *int   `json:"sample_rate"`
	Loaded     *bool  `json:"loaded"`
	Busy       *bool  `json:"busy"`
}

// breezePrepare is the shared result of one concurrent Prepare operation.
type breezePrepare struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

// BreezeService lazily starts and supervises the local Breeze-TTS server.
type BreezeService struct {
	options BreezeOptions
	client  *http.Client

	mu           sync.Mutex
	state        domain.VoiceServiceStatus
	child        *exec.Cmd
	childDone    chan struct{}
	port         int
	wsPort       int
	logWriter    *breezeLogWriter
	pending      *breezePrepare
	shuttingDown bool
	shutdownDone chan struct{}
	shutdownSeq  uint64
}

// NewBreezeService checks the required files but does not start the process.
func NewBreezeService(opts BreezeOptions) *BreezeService {
	service := &BreezeService{options: opts, client: &http.Client{}}
	if missing := service.missingMessage(); missing != "" {
		service.state = domain.VoiceServiceStatus{State: domain.VoiceStateMissing, Message: missing}
	} else {
		service.state = domain.VoiceServiceStatus{State: domain.VoiceStateStopped}
	}
	return service
}

func (b *BreezeService) missingMessage() string {
	missing := make([]string, 0, 2)
	if !fileExists(b.options.ServerExe) {
		missing = append(missing, b.options.ServerExe)
	}
	if !fileExists(b.options.Model) {
		missing = append(missing, b.options.Model)
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("缺少 Breeze-TTS 文件：%s。请运行 npm run voice:setup。", strings.Join(missing, "、"))
}

// Status returns a snapshot of the engine state.
func (b *BreezeService) Status() domain.VoiceServiceStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// BaseURL returns the loopback base URL while a child process owns a port.
func (b *BreezeService) BaseURL() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.port == 0 {
		return ""
	}
	return "http://127.0.0.1:" + strconv.Itoa(b.port)
}

// WebSocketURL returns the loopback speech-session endpoint while running.
func (b *BreezeService) WebSocketURL() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wsPort == 0 {
		return ""
	}
	return "ws://127.0.0.1:" + strconv.Itoa(b.wsPort) + "/"
}

// Prepare ensures the server is running and its model is loaded. Concurrent
// callers share one start/load operation; a caller's context only bounds its own wait.
func (b *BreezeService) Prepare(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.shuttingDown {
		if b.shutdownDone == nil || !channelClosed(b.shutdownDone) {
			b.mu.Unlock()
			return errBreezeShutdown
		}
		// A previous Shutdown has finished; a new Prepare may start a fresh child.
		b.shuttingDown = false
	}
	observedShutdown := b.shutdownSeq
	b.mu.Unlock()

	missing := b.missingMessage()
	if missing != "" {
		b.mu.Lock()
		if b.shutdownSeq == observedShutdown && !b.shuttingDown {
			b.state = domain.VoiceServiceStatus{State: domain.VoiceStateMissing, Message: missing}
		}
		b.mu.Unlock()
		return errors.New(missing)
	}

	skipReadyHealth := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		// Any Shutdown that starts after this Prepare was entered wins; never restart
		// the process behind a concurrent Shutdown's back.
		if b.shutdownSeq != observedShutdown || b.shuttingDown {
			b.mu.Unlock()
			return errBreezeShutdown
		}
		if b.pending != nil {
			op := b.pending
			b.mu.Unlock()
			return waitPrepare(ctx, op)
		}
		state := b.state
		port := b.port
		if !skipReadyHealth && state.State == domain.VoiceStateReady && port != 0 {
			b.mu.Unlock()
			health := b.healthAt(ctx, port, breezeHealthTimeout)
			if err := ctx.Err(); err != nil {
				return err
			}
			if health != nil && health.Loaded != nil && !*health.Loaded {
				// The engine is alive but its model was unloaded; force a load operation.
				skipReadyHealth = true
				continue
			}
			// Match the TS behavior: an unreachable health endpoint is not considered
			// proof of an unloaded model. Only a successful loaded=false response is.
			b.mu.Lock()
			if b.shutdownSeq != observedShutdown || b.shuttingDown {
				b.mu.Unlock()
				return errBreezeShutdown
			}
			stillReady := b.pending == nil && b.state.State == domain.VoiceStateReady && b.port == port
			b.mu.Unlock()
			if stillReady {
				return nil
			}
			continue
		}
		skipReadyHealth = false

		opCtx, cancel := context.WithCancel(context.Background())
		op := &breezePrepare{done: make(chan struct{}), cancel: cancel}
		b.pending = op
		b.mu.Unlock()
		go b.runPrepare(opCtx, op)
		return waitPrepare(ctx, op)
	}
}

func waitPrepare(ctx context.Context, op *breezePrepare) error {
	select {
	case <-op.done:
		return op.err
	default:
	}
	select {
	case <-op.done:
		return op.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *BreezeService) runPrepare(ctx context.Context, op *breezePrepare) {
	err := b.startOrLoad(ctx)
	b.mu.Lock()
	if err != nil {
		if b.shuttingDown && (errors.Is(err, context.Canceled) || errors.Is(err, errBreezeShutdown)) {
			err = errBreezeShutdown
		} else if !b.shuttingDown {
			b.state = domain.VoiceServiceStatus{State: domain.VoiceStateError, Message: err.Error()}
		}
	}
	op.err = err
	if b.pending == op {
		b.pending = nil
	}
	close(op.done)
	b.mu.Unlock()
	op.cancel()
}

func (b *BreezeService) startOrLoad(ctx context.Context) error {
	b.mu.Lock()
	if err := ctx.Err(); err != nil {
		b.mu.Unlock()
		return err
	}
	if b.shuttingDown {
		b.mu.Unlock()
		return errBreezeShutdown
	}
	hasChild := b.child != nil && !channelClosed(b.childDone)
	if hasChild {
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateStarting, Message: "正在等待 Breeze-TTS 本地服务…"}
	} else {
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateStarting, Message: "正在启动 Breeze-TTS 本地服务…"}
	}
	b.mu.Unlock()

	if !hasChild {
		if err := b.spawnServer(ctx); err != nil {
			return err
		}
	}

	deadline := time.Now().Add(breezeStartupTimeout)
	var health *breezeHealth
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !b.childAlive() {
			return b.earlyExitError()
		}
		health = b.currentHealth(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
		if health != nil && health.Status == "ok" {
			break
		}
		if !sleepContext(ctx, breezePollInterval) {
			return ctx.Err()
		}
	}
	if health == nil || health.Status != "ok" {
		return errors.New("等待 Breeze-TTS 模型加载超时")
	}

	if health.Loaded != nil && !*health.Loaded {
		b.mu.Lock()
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			return err
		}
		if b.shuttingDown {
			b.mu.Unlock()
			return errBreezeShutdown
		}
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateLoading, Message: "正在把 Breeze-TTS 模型加载到显卡…"}
		port := b.port
		b.mu.Unlock()
		if port == 0 {
			return errors.New("Breeze-TTS 本地服务未启动")
		}
		if err := b.postLoad(ctx, port); err != nil {
			return err
		}
		loadDeadline := time.Now().Add(breezeLoadTimeout)
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !b.childAlive() {
				return b.earlyExitError()
			}
			next := b.currentHealth(ctx)
			if err := ctx.Err(); err != nil {
				return err
			}
			if next != nil && next.Status == "ok" && (next.Loaded == nil || *next.Loaded) {
				health = next
				break
			}
			if time.Now().After(loadDeadline) {
				return errors.New("等待 Breeze-TTS 模型加载超时")
			}
			if !sleepContext(ctx, breezePollInterval) {
				return ctx.Err()
			}
		}
	}

	sampleRate := 24000
	if health.SampleRate != nil {
		sampleRate = *health.SampleRate
	}
	message := fmt.Sprintf("Breeze-TTS 已就绪（%d Hz）", sampleRate)
	b.mu.Lock()
	if err := ctx.Err(); err != nil {
		b.mu.Unlock()
		return err
	}
	if b.shuttingDown {
		b.mu.Unlock()
		return errBreezeShutdown
	}
	b.state = domain.VoiceServiceStatus{State: domain.VoiceStateReady, Message: message}
	b.mu.Unlock()
	return nil
}

func (b *BreezeService) spawnServer(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.options.LogFile), 0o700); err != nil {
		return fmt.Errorf("无法创建 Breeze-TTS 日志目录：%w", err)
	}
	if err := os.MkdirAll(b.options.VoicesDir, 0o700); err != nil {
		return fmt.Errorf("无法创建 Breeze-TTS 音色目录：%w", err)
	}
	logFile, err := os.OpenFile(b.options.LogFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("无法打开 Breeze-TTS 日志：%w", err)
	}
	writer := newBreezeLogWriter(logFile)
	keepWriter := false
	defer func() {
		if !keepWriter {
			_ = writer.Close()
		}
	}()
	port, wsPort, err := freeLocalPorts()
	if err != nil {
		return err
	}
	args := []string{
		b.options.Model,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--ws-port", strconv.Itoa(wsPort),
		"--voices-dir", b.options.VoicesDir,
	}
	cmd := exec.Command(b.options.ServerExe, args...)
	cmd.Dir = filepath.Dir(b.options.ServerExe)
	cmd.Stdout = writer
	cmd.Stderr = writer
	hideWindow(cmd)
	done := make(chan struct{})

	b.mu.Lock()
	if err := ctx.Err(); err != nil {
		b.mu.Unlock()
		return err
	}
	if b.shuttingDown {
		b.mu.Unlock()
		return errBreezeShutdown
	}
	if err := cmd.Start(); err != nil {
		b.mu.Unlock()
		return fmt.Errorf("无法启动 breeze-server：%w", err)
	}
	b.child = cmd
	b.childDone = done
	b.port = port
	b.wsPort = wsPort
	b.logWriter = writer
	keepWriter = true
	go b.monitorChild(cmd, done, writer)
	b.mu.Unlock()
	return nil
}

func (b *BreezeService) monitorChild(cmd *exec.Cmd, done chan struct{}, writer *breezeLogWriter) {
	waitErr := cmd.Wait()
	_ = writer.Close()
	lastLine := writer.LastLine()
	label := processExitLabel(waitErr)
	b.mu.Lock()
	if b.child == cmd && b.childDone == done {
		b.child = nil
		b.childDone = nil
		b.port = 0
		b.wsPort = 0
		if !b.shuttingDown {
			message := fmt.Sprintf("breeze-server 已退出（%s）", label)
			if lastLine != "" {
				message += "：" + lastLine
			}
			b.state = domain.VoiceServiceStatus{State: domain.VoiceStateError, Message: message}
		}
	}
	b.mu.Unlock()
	close(done)
}

func processExitLabel(err error) string {
	if err == nil {
		return "0"
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ProcessState != nil {
		if code := exitErr.ProcessState.ExitCode(); code >= 0 {
			return strconv.Itoa(code)
		}
		text := exitErr.ProcessState.String()
		if strings.HasPrefix(text, "signal: ") {
			return strings.TrimPrefix(text, "signal: ")
		}
	}
	return "unknown"
}

func (b *BreezeService) childAlive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.child != nil && !channelClosed(b.childDone)
}

func (b *BreezeService) currentHealth(ctx context.Context) *breezeHealth {
	b.mu.Lock()
	port := b.port
	b.mu.Unlock()
	if port == 0 {
		return nil
	}
	return b.healthAt(ctx, port, breezeHealthTimeout)
}

func (b *BreezeService) earlyExitError() error {
	b.mu.Lock()
	writer := b.logWriter
	b.mu.Unlock()
	lastLine := ""
	if writer != nil {
		lastLine = writer.LastLine()
	}
	if lastLine != "" {
		return fmt.Errorf("breeze-server 提前退出：%s", lastLine)
	}
	return errors.New("breeze-server 提前退出")
}

func (b *BreezeService) healthAt(ctx context.Context, port int, timeout time.Duration) *breezeHealth {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/health"
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	var health breezeHealth
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&health); err != nil {
		return nil
	}
	return &health
}

func (b *BreezeService) postLoad(ctx context.Context, port int) error {
	loadCtx, cancel := context.WithTimeout(ctx, breezeLoadTimeout)
	defer cancel()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/v1/load"
	req, err := http.NewRequestWithContext(loadCtx, http.MethodPost, endpoint, nil)
	if err != nil {
		return fmt.Errorf("Breeze-TTS 模型加载失败：%w", err)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("Breeze-TTS 模型加载失败：%w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Breeze-TTS 模型加载失败（HTTP %d）", resp.StatusCode)
	}
	return nil
}

func (b *BreezeService) Shutdown() {
	b.mu.Lock()
	if b.shuttingDown {
		done := b.shutdownDone
		b.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	b.shuttingDown = true
	b.shutdownSeq++
	done := make(chan struct{})
	b.shutdownDone = done
	op := b.pending
	if op != nil {
		op.cancel()
	}
	child := b.child
	childDone := b.childDone
	b.child = nil
	b.childDone = nil
	b.port = 0
	b.logWriter = nil
	if b.state.State != domain.VoiceStateMissing {
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateStopped}
	}
	b.mu.Unlock()

	if child != nil && child.Process != nil {
		_ = child.Process.Kill()
		if !waitForChannel(childDone, breezeShutdownGrace) {
			_ = child.Process.Kill()
			waitForChannel(childDone, breezeShutdownReap)
		}
	}
	if op != nil {
		<-op.done
	}
	close(done)
}

func channelClosed(ch chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func waitForChannel(ch <-chan struct{}, timeout time.Duration) bool {
	if ch == nil {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

func sleepContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func freeLocalPorts() (int, int, error) {
	for attempt := 0; attempt < 32; attempt++ {
		httpPort, err := freeLocalPort()
		if err != nil {
			return 0, 0, err
		}
		if httpPort >= 65535 {
			continue
		}
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", httpPort+1))
		if err != nil {
			continue
		}
		_ = listener.Close()
		return httpPort, httpPort + 1, nil
	}
	return 0, 0, errors.New("无法分配相邻的本地 HTTP/WebSocket 端口")
}

func freeLocalPort() (int, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("无法分配本地端口：%w", err)
	}
	port := 0
	if address, ok := listener.Addr().(*net.TCPAddr); ok {
		port = address.Port
	}
	if err := listener.Close(); err != nil {
		return 0, fmt.Errorf("无法释放本地端口：%w", err)
	}
	if port <= 0 {
		return 0, errors.New("无法分配本地端口")
	}
	return port, nil
}
