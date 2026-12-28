package voiceplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/voice"
)

const (
	voiceUpstreamTimeout = 180 * time.Second
	maxSpeechPCMBytes    = 64 << 20
	voiceCallTimeout     = 25 * time.Second
)

var (
	voiceHTTPClient = &http.Client{}
	// Match ^data:[^,]*, from the TypeScript clone handler; the comma is
	// deliberately followed immediately by the payload.
	dataURLPrefix = regexp.MustCompile(`^data:[^,]*,`)
)

func (p *Plugin) hasActiveVoice() bool {
	p.mu.RLock()
	paths, activeVoice := p.paths, p.activeVoice
	p.mu.RUnlock()
	return voiceFileExists(paths.BreezeVoices, activeVoice)
}

// voiceFileExists 报告某个音色文件是否存在。拆成纯函数，是为了让 voiceStatus 只取一次
// 快照，不在持有插件锁的状态下再回头读 p 的字段。
func voiceFileExists(voicesDir, voiceID string) bool {
	info, err := os.Stat(filepath.Join(voicesDir, voiceID+".breeze"))
	return err == nil && !info.IsDir()
}

// cloneVoiceID namespaces mutable cloned voice files for non-default characters,
// preventing one persona from overwriting another's voice asset in the shared
// Breeze voices directory.
func (p *Plugin) cloneVoiceID() string {
	base := p.activeVoice
	if p.characterID == "" || p.characterID == domain.DefaultCharacterID {
		return base
	}
	prefix := "u_" + strings.ReplaceAll(p.characterID, "-", "")[:12] + "_"
	if strings.HasPrefix(base, prefix) {
		return base
	}
	remaining := 64 - len(prefix)
	if len(base) > remaining {
		base = base[:remaining]
	}
	return prefix + base
}

func (p *Plugin) voiceStatus() domain.VoiceStatus {
	p.mu.RLock()
	cfg, breeze, asr := p.config, p.breeze, p.asr
	paths, activeVoice := p.paths, p.activeVoice
	p.mu.RUnlock()
	defaults := domain.VoiceDefaults{
		Instruction: cfg.DefaultInstruction,
		Seed:        cfg.Seed,
	}
	if voiceFileExists(paths.BreezeVoices, activeVoice) {
		defaults.VoiceID = activeVoice
	}
	status := domain.VoiceStatus{Defaults: defaults}
	// Stop 会把 breeze/asr 置空，而正在返回的请求仍可能来读一次状态：这里回「未启动」，
	// 而不是空指针崩溃。
	if breeze != nil {
		status.Breeze = breeze.Status()
	} else {
		status.Breeze = domain.VoiceServiceStatus{State: domain.VoiceStateStopped, Message: "语音插件未启动。"}
	}
	if asr != nil {
		status.ASR = asr.Status()
	}
	return status
}

func (p *Plugin) handleVoicePrepare(writer responseRecorder) error {
	p.logInfo("voice.prepare_requested", diagnostics.Fields{"characterId": p.characterID})
	p.startBackgroundTask(func(ctx context.Context) {
		if err := p.breeze.Prepare(ctx); err != nil {
			p.logWarn("voice.tts_prepare_failed", diagnostics.Fields{"error": err})
		}
	})
	p.startBackgroundTask(func(ctx context.Context) {
		if err := p.asr.Load(ctx); err != nil {
			p.logWarn("voice.asr_prepare_failed", diagnostics.Fields{"error": err})
		}
	})
	respondJSON(writer, http.StatusOK, p.voiceStatus())
	return nil
}

type ttsUpstreamRequest struct {
	Model          string  `json:"model"`
	Input          string  `json:"input"`
	Voice          string  `json:"voice,omitempty"`
	Instructions   string  `json:"instructions"`
	ResponseFormat string  `json:"response_format"`
	StreamFormat   string  `json:"stream_format"`
	Seed           int     `json:"seed"`
	CfgScale       float64 `json:"cfg_scale"`
	SplitChars     int     `json:"split_chars"`
}

func (p *Plugin) handleVoiceCallRequest(writer responseRecorder, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	payload, err := decodeVoiceCallRequest(raw)
	if err != nil {
		return err
	}
	stream, modelName := p.currentModel()
	ctx, cancel := context.WithTimeout(request.Context(), voiceCallTimeout)
	defer cancel()
	decision, err := p.options.Generations.RequestVoiceCallForCharacter(ctx, p.characterID, payload.SessionID, stream, modelName)
	if err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		p.logWarn("voice.call_request_failed", diagnostics.Fields{
			"error": err,
		})
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.NewRequestError(http.StatusGatewayTimeout, "大肥鱼没来得及接电话，等会儿再打一次吧。")
		}
		var requestErr *domain.RequestError
		if errors.As(err, &requestErr) {
			return err
		}
		return domain.NewRequestError(http.StatusBadGateway, "没能拨通，等会儿再试试吧。")
	}
	respondJSON(writer, http.StatusOK, decision)
	return nil
}

func voiceCallEndMessage(reason string) string {
	switch reason {
	case "declined":
		return "【通话状态更新】你拒绝了主人的语音通话邀请，这通电话没有接通，已经结束。现在你们不在语音通话中。"
	case "missed":
		return "【通话状态更新】主人的语音通话没有接通（超时或未接听），已经结束。现在你们不在语音通话中。"
	case "cancelled":
		return "【通话状态更新】主人取消了尚未接通的语音通话，来电已经结束。现在你们不在语音通话中。"
	default:
		return "【通话状态更新】主人挂断了刚才的语音通话，通话已经结束。现在你们不在语音通话中，请按普通聊天继续。"
	}
}

func (p *Plugin) handleVoiceCallEnd(writer responseRecorder, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	payload, err := decodeVoiceCallEndRequest(raw)
	if err != nil {
		return err
	}
	if payload.SessionID != "" {
		session, err := p.options.Store.GetSessionWithPositions(payload.SessionID)
		if err != nil {
			return fmt.Errorf("api: load session for call end: %w", err)
		}
		if session == nil {
			return domain.NewRequestError(http.StatusNotFound, "Session not found")
		}
		if session.Session.CharacterID != p.characterID {
			return domain.NewRequestError(http.StatusNotFound, "Session not found")
		}
		if err := p.options.Store.AppendCallEvent(payload.SessionID, voiceCallEndMessage(payload.Reason)); err != nil {
			p.logWarn("voice.call_end_persist_failed", diagnostics.Fields{"sessionId": payload.SessionID, "reason": payload.Reason, "error": err})
			return domain.NewRequestError(http.StatusInternalServerError, "没能记录通话结束状态。")
		}
	}
	respondJSON(writer, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: true})
	return nil
}

func (p *Plugin) handleVoiceTTS(writer responseRecorder, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	speech, err := decodeVoiceSpeechRequest(raw)
	if err != nil {
		return err
	}
	if err := p.breeze.Prepare(request.Context()); err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		message := p.breeze.Status().Message
		if message == "" {
			message = "本地语音合成引擎不可用。"
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, message)
	}
	baseURL := p.breeze.BaseURL()
	if baseURL == "" {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成引擎未启动。")
	}
	p.mu.RLock()
	cfg := p.config
	p.mu.RUnlock()
	started := time.Now()
	seed := cfg.Seed
	if speech.Seed != nil {
		seed = *speech.Seed
	}
	// tone 归一化：带情绪的一轮翻成英文表演指导并开引导，中性的一轮留在 1.0。
	// 前端在 instruction 里放的其实是「tone 或用户设置的默认指令」，两者走同一套规则。
	plan := planSpeech(cfg.DefaultInstruction, speech.Instruction)
	text := injectEmotionTag(speech.Text, emotionTagText(plan.Tag, speech.Text))
	cfgScale := requiredCfgScale(cfg.CfgScale, plan.Emotional, plan.Tag.Name != "" || containsEmotionTag(speech.Text))
	p.logInfo("voice.tts_started", diagnostics.Fields{
		"textRunes":   len([]rune(text)),
		"cfgScale":    cfgScale,
		"emotional":   plan.Emotional,
		"event":       plan.Tag.Name,
		"instruction": plan.Instruction,
	})
	upstreamBody := ttsUpstreamRequest{
		Model:          "breeze",
		Input:          text,
		Instructions:   plan.Instruction,
		ResponseFormat: "pcm",
		StreamFormat:   "audio",
		Seed:           seed,
		CfgScale:       cfgScale,
		SplitChars:     voice.SpeechSplitChars,
	}
	if p.hasActiveVoice() {
		upstreamBody.Voice = p.activeVoice
	}
	encoded, err := json.Marshal(upstreamBody)
	if err != nil {
		return fmt.Errorf("api: encode speech request: %w", err)
	}
	ctx, cancel := context.WithTimeout(request.Context(), voiceUpstreamTimeout)
	defer cancel()
	upstreamRequest, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		baseURL+"/v1/audio/speech",
		bytes.NewReader(encoded),
	)
	if err != nil {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成引擎没有响应，请稍后重试。")
	}
	upstreamRequest.Header.Set("Content-Type", "application/json")
	response, err := voiceHTTPClient.Do(upstreamRequest)
	if err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成引擎没有响应，请稍后重试。")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return domain.NewRequestError(
			http.StatusServiceUnavailable,
			fmt.Sprintf("本地语音合成失败（HTTP %d）。", response.StatusCode),
		)
	}

	pcm, readErr := io.ReadAll(io.LimitReader(response.Body, maxSpeechPCMBytes+1))
	if readErr != nil {
		if request.Context().Err() != nil {
			return nil
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成返回音频时中断，请稍后重试。")
	}
	if len(pcm) == 0 {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成没有返回音频。")
	}
	if len(pcm) > maxSpeechPCMBytes {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音回复过长，请缩短内容后重试。")
	}
	sampleRate := 24000
	if headerRate, parseErr := strconv.Atoi(response.Header.Get("X-Sample-Rate")); parseErr == nil && headerRate > 0 {
		sampleRate = headerRate
	}
	normalized, stats, normalizeErr := voice.NormalizeSpeechPCM16(pcm, sampleRate)
	if normalizeErr != nil {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成返回了无法处理的音频。")
	}

	header := writer.Header()
	header.Set("Content-Type", "audio/pcm")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Sample-Rate", strconv.Itoa(sampleRate))
	header.Set("X-Sample-Format", "s16le")
	header.Set("Content-Length", strconv.Itoa(len(normalized)))
	header.Set("X-Xder-Audio-Gain-Db", fmt.Sprintf("%.2f", stats.GainDB))
	header.Set("X-Xder-Audio-Rms-Db", fmt.Sprintf("%.2f", stats.OutputRMSDB))
	header.Set("X-Xder-Audio-Peak-Db", fmt.Sprintf("%.2f", stats.OutputPeakDB))
	writer.WriteHeader(http.StatusOK)
	if _, writeErr := writer.Write(normalized); writeErr != nil {
		return nil
	}
	p.logInfo("voice.tts_completed", diagnostics.Fields{"pcmBytes": len(normalized), "durationMs": time.Since(started).Milliseconds()})
	return nil
}

// decodeNodeBase64 mirrors Buffer.from(value, "base64"): it accepts the
// standard and URL-safe alphabets, tolerates missing padding, ignores invalid
// characters, and stops at the first padding character.
func decodeNodeBase64(value string) []byte {
	if padding := strings.IndexByte(value, '='); padding >= 0 {
		value = value[:padding]
	}
	decoded := make([]byte, 0, len(value)*3/4)
	var quartet [4]byte
	count := 0
	for index := 0; index < len(value); index++ {
		character := value[index]
		var sextet byte
		switch {
		case character >= 'A' && character <= 'Z':
			sextet = character - 'A'
		case character >= 'a' && character <= 'z':
			sextet = character - 'a' + 26
		case character >= '0' && character <= '9':
			sextet = character - '0' + 52
		case character == '+' || character == '-':
			sextet = 62
		case character == '/' || character == '_':
			sextet = 63
		default:
			continue
		}
		quartet[count] = sextet
		count++
		if count == 4 {
			decoded = append(decoded,
				quartet[0]<<2|quartet[1]>>4,
				quartet[1]<<4|quartet[2]>>2,
				quartet[2]<<6|quartet[3],
			)
			count = 0
		}
	}
	switch count {
	case 2:
		decoded = append(decoded, quartet[0]<<2|quartet[1]>>4)
	case 3:
		decoded = append(decoded,
			quartet[0]<<2|quartet[1]>>4,
			quartet[1]<<4|quartet[2]>>2,
		)
	}
	return decoded
}

func decodeReferenceAudio(value string) ([]byte, error) {
	encoded := trimJS(dataURLPrefix.ReplaceAllString(value, ""))
	audio := decodeNodeBase64(encoded)
	if len(audio) < 44 || string(audio[0:4]) != "RIFF" || string(audio[8:12]) != "WAVE" {
		return nil, errors.New("reference audio is not WAV")
	}
	return audio, nil
}

func writeReferenceAudioPart(writer *multipart.Writer, audio []byte) error {
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="ref_audio"; filename="reference.wav"`)
	header.Set("Content-Type", "audio/wav")
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(audio)
	return err
}

func truncateUTF16(value string, limit int) string {
	units := utf16.Encode([]rune(value))
	if len(units) <= limit {
		return value
	}
	return string(utf16.Decode(units[:limit]))
}

func (p *Plugin) handleVoiceClone(writer responseRecorder, request *http.Request) error {
	raw, err := jsonRequestBody(request)
	if err != nil {
		return err
	}
	clone, err := decodeVoiceCloneRequest(raw)
	if err != nil {
		return err
	}
	if err := p.breeze.Prepare(request.Context()); err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		message := p.breeze.Status().Message
		if message == "" {
			message = "本地语音合成引擎不可用。"
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, message)
	}
	baseURL := p.breeze.BaseURL()
	if baseURL == "" {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成引擎未启动。")
	}
	audio, err := decodeReferenceAudio(clone.AudioBase64)
	if err != nil {
		return domain.NewRequestError(http.StatusBadRequest, "参考音频需要是 WAV 文件")
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := writeReferenceAudioPart(form, audio); err != nil {
		return fmt.Errorf("api: write reference audio: %w", err)
	}
	if err := form.WriteField("ref_text", trimJS(clone.RefText)); err != nil {
		return fmt.Errorf("api: write ref_text: %w", err)
	}
	cloneVoiceID := p.cloneVoiceID()
	if err := form.WriteField("name", cloneVoiceID); err != nil {
		return fmt.Errorf("api: write voice name: %w", err)
	}
	description := trimJS(clone.Description)
	if description == "" {
		description = "大肥鱼的自定义音色"
	}
	if err := form.WriteField("description", description); err != nil {
		return fmt.Errorf("api: write voice description: %w", err)
	}
	if err := form.Close(); err != nil {
		return fmt.Errorf("api: close voice form: %w", err)
	}

	ctx, cancel := context.WithTimeout(request.Context(), voiceUpstreamTimeout)
	defer cancel()
	upstreamRequest, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		baseURL+"/v1/voices",
		bytes.NewReader(body.Bytes()),
	)
	if err != nil {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音引擎没有响应，请稍后重试。")
	}
	upstreamRequest.Header.Set("Content-Type", form.FormDataContentType())
	response, err := voiceHTTPClient.Do(upstreamRequest)
	if err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音引擎没有响应，请稍后重试。")
	}
	defer response.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 64*1024))
	if readErr != nil {
		if request.Context().Err() != nil {
			return nil
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音引擎没有响应，请稍后重试。")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := truncateUTF16(strings.ToValidUTF8(string(responseBody), ""), 200)
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", response.StatusCode)
		}
		return domain.NewRequestError(http.StatusBadRequest, "克隆音色失败："+detail)
	}
	respondJSON(writer, http.StatusOK, domain.VoiceCloneResult{VoiceID: cloneVoiceID})
	return nil
}

func (p *Plugin) handleVoiceTranscribe(writer responseRecorder, request *http.Request) error {
	raw, isBuffer := bufferRequestBody(request)
	if !isBuffer {
		return domain.NewRequestError(http.StatusBadRequest, "Expected an audio/wav body")
	}
	decoded, err := voice.DecodePCM16WAV(raw)
	if err != nil {
		return domain.NewRequestError(http.StatusBadRequest, err.Error())
	}
	if len(decoded.Samples) == 0 {
		respondJSON(writer, http.StatusOK, domain.VoiceTranscription{Text: "", ElapsedMs: 0})
		return nil
	}
	result, err := p.asr.Transcribe(request.Context(), decoded.Samples, decoded.SampleRate)
	if err != nil {
		if request.Context().Err() != nil {
			return nil
		}
		message := p.asr.Status().Message
		if message == "" {
			if err.Error() != "" {
				message = err.Error()
			} else {
				message = "本地语音识别失败"
			}
		}
		return domain.NewRequestError(http.StatusServiceUnavailable, message)
	}
	if trimJS(result.Text) == "" {
		p.logInfo("voice.transcribed", diagnostics.Fields{"empty": true, "elapsedMs": result.ElapsedMs})
		respondJSON(writer, http.StatusOK, result)
		return nil
	}
	p.mu.RLock()
	voiceprintEnabled := p.config.VoiceprintEnabled
	p.mu.RUnlock()
	var speaker *voice.SpeakerMatch
	if voiceprintEnabled {
		func() {
			defer func() { _ = recover() }()
			speaker = p.speakers.Identify(decoded.Samples)
		}()
	}
	if speaker != nil {
		result.SpeakerID = speaker.ID
		switch {
		case speaker.Name != "":
			result.SpeakerName = speaker.Name
		case speaker.IsNew:
			// A brand-new anonymous cluster is not yet someone we know.
			result.SpeakerName = "陌生的声音"
		default:
			// Matched an existing anonymous voiceprint. Keep that fact visible
			// instead of presenting every unnamed profile as a stranger.
			result.SpeakerName = "熟悉的声音"
		}
	}
	// 通话模式多问一句：这句话是不是跟她说的。
	// 语音条由用户自己按开关，不带 gate 参数，行为完全不变。
	gated := false
	gateReason := ""
	if request.URL.Query().Get("gate") == "1" {
		sheAsked := request.URL.Query().Get("asked") == "1"
		addressed, combined, reason := p.judge(p.characterID, result.Text, speaker, sheAsked)
		result.Addressed = &addressed
		result.GateReason = reason
		gated = true
		gateReason = reason
		if addressed && combined != result.Text {
			result.PrefixMerged = true
			result.Text = combined
		}
	}
	p.logInfo("voice.transcribed", diagnostics.Fields{"empty": false, "elapsedMs": result.ElapsedMs, "speakerMatched": speaker != nil, "speakerNew": speaker != nil && speaker.IsNew, "voiceprintEnabled": voiceprintEnabled, "gated": gated, "addressed": gated && result.Addressed != nil && *result.Addressed, "mergedPrefix": result.PrefixMerged, "gateReason": gateReason})
	respondJSON(writer, http.StatusOK, result)
	return nil
}
