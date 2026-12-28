package voice

// 唤醒词检测：只在听到某个称呼时才醒来。
//
// 判定在本地完成（不联网、不转写全文）：把一小段音频喂给关键词模型，
// 命中就返回命中的称呼，没命中就是一串空结果。这样沉默态的开销只有几毫秒，
// 也不需要为环境里的闲聊付模型调用费。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"xder-chat-bot/server/internal/wakeword"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

// WakeService owns the keyword spotter. The model is loaded lazily and reused;
// keywords change with the character's forms of address and are set per stream,
// so renaming never reloads the model.
type WakeService struct {
	mu       sync.Mutex
	paths    Paths
	spotter  *sherpa.KeywordSpotter
	keywords string
	loading  bool
	err      error
}

// NewWakeService returns a service bound to the resolved model paths.
func NewWakeService(paths Paths) *WakeService {
	return &WakeService{paths: paths}
}

// Available reports whether all model files are present on disk.
func (w *WakeService) Available() bool {
	for _, path := range []string{w.paths.KWSEncoder, w.paths.KWSDecoder, w.paths.KWSJoiner, w.paths.KWSTokens} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

// Keywords returns the keyword file body for the given forms of address.
func Keywords(words []string) (string, error) {
	return wakeword.Lines(words)
}

// ensureLocked makes sure the spotter is loaded for exactly this keyword body.
// The engine requires keywords at construction time, so a changed set of forms
// of address rebuilds the spotter (~100ms) instead of patching it per stream.
func (w *WakeService) ensureLocked(ctx context.Context, body string) error {
	if w.spotter != nil && w.keywords == body {
		return nil
	}
	if w.spotter != nil {
		sherpa.DeleteKeywordSpotter(w.spotter)
		w.spotter = nil
	}
	if !w.Available() {
		return errors.New("缺少唤醒词模型文件")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	config := &sherpa.KeywordSpotterConfig{
		FeatConfig: sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80},
		ModelConfig: sherpa.OnlineModelConfig{
			Transducer: sherpa.OnlineTransducerModelConfig{
				Encoder: w.paths.KWSEncoder,
				Decoder: w.paths.KWSDecoder,
				Joiner:  w.paths.KWSJoiner,
			},
			Tokens:     w.paths.KWSTokens,
			NumThreads: 2,
			Provider:   "cpu",
		},
		MaxActivePaths:    4,
		KeywordsScore:     1.5,
		KeywordsThreshold: 0.25,
		KeywordsBuf:       body,
		KeywordsBufSize:   len(body),
	}
	spotter := sherpa.NewKeywordSpotter(config)
	if spotter == nil {
		return errors.New("唤醒词模型加载失败")
	}
	w.spotter = spotter
	w.keywords = body
	return nil
}

// Detect feeds one utterance and reports which keyword fired. An empty string
// means nothing fired. Keywords are rebuilt only when the address list changes.
func (w *WakeService) Detect(ctx context.Context, words []string, samples []float32, sampleRate int) (string, error) {
	if len(samples) == 0 {
		return "", nil
	}
	if sampleRate != 16000 {
		return "", fmt.Errorf("唤醒词检测只接受 16kHz 音频，收到 %d", sampleRate)
	}
	body, err := Keywords(words)
	if err != nil {
		return "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ensureLocked(ctx, body); err != nil {
		return "", err
	}
	stream := sherpa.NewKeywordStream(w.spotter)
	if stream == nil {
		return "", errors.New("唤醒词流创建失败")
	}
	defer sherpa.DeleteOnlineStream(stream)
	stream.AcceptWaveform(sampleRate, samples)
	stream.InputFinished()
	// 结果必须边解码边取：解码推进后引擎会给出当前帧的命中，
	// 循环结束再取通常只剩最后一次窗口，容易漏掉句子中间叫的那一声。
	hit := ""
	for w.spotter.IsReady(stream) {
		w.spotter.Decode(stream)
		if result := w.spotter.GetResult(stream); result != nil {
			if keyword := strings.TrimSpace(result.Keyword); keyword != "" {
				hit = keyword
			}
		}
	}
	if hit == "" {
		if result := w.spotter.GetResult(stream); result != nil {
			hit = strings.TrimSpace(result.Keyword)
		}
	}
	return hit, nil
}
