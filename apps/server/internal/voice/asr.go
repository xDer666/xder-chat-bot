package voice

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"xder-chat-bot/server/internal/domain"
)

type asrLoadCall struct {
	done chan struct{}
	err  error
}

// AsrService lazily loads a strictly local SenseVoice recognizer.
type AsrService struct {
	modelPath  string
	tokensPath string
	threads    int

	mu         sync.Mutex
	state      domain.VoiceServiceStatus
	recognizer *sherpa_onnx.OfflineRecognizer
	loading    *asrLoadCall
	decodeSem  chan struct{}
}

// NewAsrService resolves the CPU thread count and checks model files without
// loading the native model. A threads value <= 0 selects the automatic rule.
func NewAsrService(modelPath, tokensPath string, threads int) *AsrService {
	workerThreads := threads
	if workerThreads <= 0 {
		workerThreads = runtime.NumCPU() - 2
		if workerThreads < 2 {
			workerThreads = 2
		}
		if workerThreads > 6 {
			workerThreads = 6
		}
	}
	service := &AsrService{
		modelPath:  modelPath,
		tokensPath: tokensPath,
		threads:    workerThreads,
		decodeSem:  make(chan struct{}, 1),
	}
	service.decodeSem <- struct{}{}
	if missing := service.missingMessage(); missing != "" {
		service.state = domain.VoiceServiceStatus{State: domain.VoiceStateMissing, Message: missing}
	} else {
		service.state = domain.VoiceServiceStatus{State: domain.VoiceStateStopped}
	}
	return service
}

func (a *AsrService) missingMessage() string {
	missing := make([]string, 0, 2)
	if !fileExists(a.modelPath) {
		missing = append(missing, a.modelPath)
	}
	if !fileExists(a.tokensPath) {
		missing = append(missing, a.tokensPath)
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("缺少 SenseVoice 模型文件：%s。请运行 npm run voice:setup。", strings.Join(missing, "、"))
}

// Status returns a snapshot of the ASR engine state.
func (a *AsrService) Status() domain.VoiceServiceStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// Load performs the one-time native model load. Concurrent callers share the
// in-flight load; the C API itself is synchronous and cannot be interrupted.
func (a *AsrService) Load(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.recognizer != nil {
		a.mu.Unlock()
		return nil
	}
	if a.loading != nil {
		call := a.loading
		a.mu.Unlock()
		return waitAsrLoad(ctx, call)
	}
	if missing := a.missingMessage(); missing != "" {
		a.state = domain.VoiceServiceStatus{State: domain.VoiceStateMissing, Message: missing}
		a.mu.Unlock()
		return errors.New(missing)
	}
	call := &asrLoadCall{done: make(chan struct{})}
	a.loading = call
	a.state = domain.VoiceServiceStatus{State: domain.VoiceStateLoading, Message: "正在加载 SenseVoice 本地识别模型…"}
	a.mu.Unlock()
	go a.runLoad(call)
	return waitAsrLoad(ctx, call)
}

func waitAsrLoad(ctx context.Context, call *asrLoadCall) error {
	select {
	case <-call.done:
		return call.err
	default:
	}
	select {
	case <-call.done:
		return call.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *AsrService) runLoad(call *asrLoadCall) {
	started := time.Now()
	config := &sherpa_onnx.OfflineRecognizerConfig{
		FeatConfig: sherpa_onnx.FeatureConfig{SampleRate: 16000, FeatureDim: 80},
		ModelConfig: sherpa_onnx.OfflineModelConfig{
			SenseVoice: sherpa_onnx.OfflineSenseVoiceModelConfig{
				Model:                       a.modelPath,
				Language:                    "auto",
				UseInverseTextNormalization: 1,
			},
			Tokens:     a.tokensPath,
			NumThreads: a.threads,
			Provider:   "cpu",
			Debug:      0,
		},
	}
	recognizer := sherpa_onnx.NewOfflineRecognizer(config)
	if recognizer == nil {
		err := errors.New("SenseVoice 加载失败")
		a.mu.Lock()
		call.err = err
		a.loading = nil
		a.state = domain.VoiceServiceStatus{State: domain.VoiceStateError, Message: err.Error()}
		close(call.done)
		a.mu.Unlock()
		return
	}
	elapsedMs := int(math.Round(float64(time.Since(started)) / float64(time.Millisecond)))
	a.mu.Lock()
	a.recognizer = recognizer
	call.err = nil
	a.loading = nil
	a.state = domain.VoiceServiceStatus{
		State:   domain.VoiceStateReady,
		Message: fmt.Sprintf("SenseVoice 已就绪（加载 %d ms）", elapsedMs),
	}
	close(call.done)
	a.mu.Unlock()
}

// Transcribe loads the recognizer and serializes native decode calls while
// allowing waiting callers to stop waiting when their context is canceled.
func (a *AsrService) Transcribe(ctx context.Context, samples []float32, sampleRate int) (domain.VoiceTranscription, error) {
	if err := ctx.Err(); err != nil {
		return domain.VoiceTranscription{}, err
	}
	if err := a.Load(ctx); err != nil {
		return domain.VoiceTranscription{}, err
	}
	a.mu.Lock()
	recognizer := a.recognizer
	a.mu.Unlock()
	if recognizer == nil {
		return domain.VoiceTranscription{}, errors.New("SenseVoice 未加载")
	}
	if len(samples) == 0 {
		return domain.VoiceTranscription{}, nil
	}
	if sampleRate <= 0 {
		return domain.VoiceTranscription{}, errors.New("无效的采样率")
	}

	select {
	case <-a.decodeSem:
		defer func() { a.decodeSem <- struct{}{} }()
	case <-ctx.Done():
		return domain.VoiceTranscription{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return domain.VoiceTranscription{}, err
	}

	started := time.Now()
	stream := sherpa_onnx.NewOfflineStream(recognizer)
	if stream == nil {
		return domain.VoiceTranscription{}, errors.New("无法创建 SenseVoice 识别流")
	}
	defer sherpa_onnx.DeleteOfflineStream(stream)
	// The official binding indexes samples[0] without a length check; the empty
	// slice was handled above before entering native code.
	stream.AcceptWaveform(sampleRate, samples)
	recognizer.Decode(stream)
	result := stream.GetResult()
	elapsedMs := int(math.Round(float64(time.Since(started)) / float64(time.Millisecond)))
	text := ""
	emotion := ""
	event := ""
	if result != nil {
		text = trimJS(result.Text)
		// SenseVoice 一次识别同时给出语气和声音事件，标签形如 <|NEUTRAL|>、<|Laughter|>。
		// 中性语气和普通的「在说话」没有信息量，这里直接吞掉，只把有内容的往上送。
		emotion = trimVoiceToken(result.Emotion)
		event = trimVoiceToken(result.Event)
		if emotion == "neutral" {
			emotion = ""
		}
		if event == "speech" {
			event = ""
		}
	}
	if err := ctx.Err(); err != nil {
		return domain.VoiceTranscription{}, err
	}
	return domain.VoiceTranscription{
		Text:      text,
		ElapsedMs: elapsedMs,
		Emotion:   emotion,
		Event:     event,
	}, nil
}

// trimVoiceToken 把模型吐出的 <|HAPPY|> 这类带壳标签还原成干净的词；
// 没识别出来时模型可能给出空串或 unknown，一并当作没有。
func trimVoiceToken(value string) string {
	v := strings.TrimSpace(value)
	v = strings.TrimPrefix(v, "<|")
	v = strings.TrimSuffix(v, "|>")
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "unknown" || v == "<unk>" || v == "unk" {
		return ""
	}
	return v
}
