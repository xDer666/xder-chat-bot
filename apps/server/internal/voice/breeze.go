package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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
	// breezeSpawnCleanupTimeout 是「拉起新引擎之前，等上一代引擎真正退出」的上限。
	// 正常情况下 Job 早已为空，这一步不做任何事；只有上一次 Kill 被内核拖住时才会等。
	breezeSpawnCleanupTimeout = 2 * time.Second
)

var errBreezeShutdown = errors.New("Breeze-TTS 已关闭")

// BreezeOptions configures the local Breeze-TTS child process.
type BreezeOptions struct {
	ServerExe string
	Model     string
	VoicesDir string
	LogFile   string
	// Job 是整个应用共享的引擎回收容器（见 EngineJob）。留空时本服务自建一个，
	// 主要用于测试；生产路径由 voiceplugin.EnginePool 传入唯一的那一个。
	Job *EngineJob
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
//
// 「本应用到底有没有引擎在跑」由 options.Job 这个 Job Object 回答（见 EngineJob）：
// 拉起之前先确认里面一个进程都不剩，Shutdown 之后再确认一次。只靠 child 记账不够 ——
// Kill 与关句柄都是异步的，Shutdown 返回时进程未必已经消失，而记账在那一刻已经清空了。
//
// childExitPending 表示上一次 Shutdown 结束时仍没能确认引擎进程退出（Kill 只是「请求」
// 结束，Job 也可能看不见它：绑定失败、或非 Windows 平台没有 Job）。在它被证实退出之前
// Prepare 一律拒绝拉起第二个引擎 —— 宁可语音暂时不可用，也不要两个引擎一起吃显存。
type BreezeService struct {
	options BreezeOptions
	client  *http.Client

	mu               sync.Mutex
	state            domain.VoiceServiceStatus
	child            *exec.Cmd
	childDone        chan struct{}
	childExitPending bool
	port             int
	wsPort           int
	logWriter        *breezeLogWriter
	pending          *breezePrepare
	shuttingDown     bool
	shutdownDone     chan struct{}
	shutdownSeq      uint64
}

// NewBreezeService checks the required files but does not start the process.
func NewBreezeService(opts BreezeOptions) *BreezeService {
	if opts.Job == nil {
		opts.Job = NewEngineJob()
	}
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
	if b == nil {
		// 插件停用后 Plugin 会丢掉对服务的引用，正在返回的 HTTP 处理器仍可能读状态；
		// 这里给一个「已停止」而不是空指针崩溃。
		return domain.VoiceServiceStatus{State: domain.VoiceStateStopped, Message: "本地语音合成引擎未启动。"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// BaseURL returns the loopback base URL while a child process owns a port.
func (b *BreezeService) BaseURL() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.port == 0 {
		return ""
	}
	return "http://127.0.0.1:" + strconv.Itoa(b.port)
}

// WebSocketURL returns the loopback speech-session endpoint while running.
func (b *BreezeService) WebSocketURL() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wsPort == 0 {
		return ""
	}
	return "ws://127.0.0.1:" + strconv.Itoa(b.wsPort) + "/"
}

// ProcessID 返回当前引擎子进程的进程号；没有子进程时返回 0。
func (b *BreezeService) ProcessID() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.child == nil || b.child.Process == nil || channelClosed(b.childDone) {
		return 0
	}
	return b.child.Process.Pid
}

// Prepare ensures the server is running and its model is loaded. Concurrent
// callers share one start/load operation; a caller's context only bounds its own wait.
func (b *BreezeService) Prepare(ctx context.Context) error {
	if b == nil {
		// 插件停用后 Plugin 会丢掉引用，但已经进入的请求仍可能调用到这里。
		return errBreezeShutdown
	}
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
	childExitPending := b.childExitPending
	if hasChild {
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateStarting, Message: "正在等待 Breeze-TTS 本地服务…"}
	} else {
		b.state = domain.VoiceServiceStatus{State: domain.VoiceStateStarting, Message: "正在启动 Breeze-TTS 本地服务…"}
	}
	b.mu.Unlock()

	if !hasChild {
		if childExitPending {
			// 上一个引擎还没被证实退出：此时拉起新进程必然并存两个引擎。
			return errors.New("上一个 Breeze-TTS 引擎还没退出，暂时不重新启动；请稍后重试，仍然失败就重启应用")
		}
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
	// 拉起新引擎之前，先确认 Job 里没有上一代的残留进程。
	//
	// 只靠 b.child 记账不够：Shutdown 在拿到 child 之后就把字段清空了，而 Kill 与关句柄
	// 都是异步的，那一刻进程未必真的消失。于是「refs 归零 → 引擎被关掉 → 请求又把它拉起」
	// 这条路上会出现两个 breeze-server 同时吃显存，第二个还会因为 b.child 已经不是它而
	// 永远没人回收。这里用内核事实兜底：Job 里还有活的就先结束、等到空为止，等不到就报错，
	// 宁可暂时不给语音，也不允许同时跑两个引擎。
	if err := b.options.Job.EnsureEmpty(breezeSpawnCleanupTimeout); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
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
	// 登记进全进程共用的 Job（见 EngineJob）：应用被强杀时由内核顺手结束引擎，不再留下
	// 占着显存的孤儿进程 —— 之前 7 个 breeze-server 残留把显存吃到 11125 MiB、合成掉到
	// 0.25x 实时，就是这么来的。绑定失败不阻断合成，只是退化成旧行为，所以在解锁后补
	// 一条 warning。
	bindErr := b.options.Job.Bind(cmd)
	b.child = cmd
	b.childDone = done
	b.port = port
	b.wsPort = wsPort
	b.logWriter = writer
	keepWriter = true
	go b.monitorChild(cmd, done, writer)
	b.mu.Unlock()
	if bindErr != nil {
		log.Printf("voice: 未能把 breeze-server 登记进引擎 Job（%v）：强杀应用会留下引擎进程，需要手动结束 %s", bindErr, b.options.ServerExe)
	}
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
	// 无论是哪个子进程退出，都解除「上一次没确认退出」的禁令：禁令期间不允许拉起新
	// 引擎，所以此刻退出的必然是那个被挂起的进程。这是它退出的唯一可靠信号。
	b.childExitPending = false
	b.mu.Unlock()
	// 引擎退出时它可能还留下了同 Job 里的子进程；那些进程交给下一次拉起前的
	// EngineJob.EnsureEmpty 统一清掉 —— 这里不能碰 Job，因为此刻 Job 里可能已经
	// 有别的实例刚拉起的新引擎。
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
	if b == nil {
		return
	}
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
	// 以内核事实收尾：Job 里还剩谁就结束谁，直到确认为空。
	//
	// 这一步不能省。b.child 在上面已经被清空，Kill 又只是「请求」结束进程；一旦内核
	// 回收被拖住（例如线程卡在显卡驱动里），函数返回时引擎还活着，而记账里已经没有
	// 它了 —— 下一次 Prepare 就会凭空拉起第二个引擎，两个一起占显存、一起抢 GPU。
	reapErr := b.options.Job.EnsureEmpty(breezeShutdownReap)
	if reapErr != nil {
		log.Printf("voice: 关闭 Breeze-TTS 后仍有引擎进程残留：%v", reapErr)
	}
	// 仍然没确认退出时留下禁令，让下一次 Prepare 只报错、不拉起第二个引擎；等
	// monitorChild 收到退出信号后自动解除。判定分两种：
	//   - 有 Job 可查（Windows）：EnsureEmpty 成功就等于内核里确实没有引擎了，
	//     哪怕 Wait 还没收尸（它还要等输出管道读完）也不算残留；
	//   - 没 Job 可查：只能看 *exec.Cmd 的退出信号。
	childConfirmedGone := child == nil || child.Process == nil
	if !childConfirmedGone {
		if b.options.Job.Verifiable() {
			// Job 的进程列表就是权威答案：清空成功才算确认。
			childConfirmedGone = reapErr == nil
		} else {
			childConfirmedGone = channelClosed(childDone)
		}
	}
	if !childConfirmedGone {
		b.mu.Lock()
		b.childExitPending = true
		b.mu.Unlock()
		log.Printf("voice: breeze-server（PID %d）在关闭超时后仍未退出，先禁止重新拉起引擎", child.Process.Pid)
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
