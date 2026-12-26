package voiceplugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/voice"
)

type voiceStreamStart struct {
	Type        string `json:"type"`
	Instruction string `json:"instruction"`
	Seed        *int   `json:"seed"`
}

type voiceStreamInput struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Instruction string `json:"instruction"`
}

type breezeStreamEvent struct {
	Type       string `json:"type"`
	SampleRate int    `json:"sample_rate"`
	Message    string `json:"message"`
}

func writeVoiceStreamError(socket *voice.WebSocket, message string) {
	payload, _ := json.Marshal(map[string]string{"type": "error", "message": message})
	_ = socket.WriteText(payload)
}

// breezeRelay 桥接一条浏览器语音连接与一条 Breeze 合成会话。
//
// 两个方向的帧名并不相同，改语气时必须分开看（这正是之前「语气指令从不生效」的根因）：
//   - 浏览器 → 本服务：start / instruction_set / text / flush / end / cancel，
//     这是前端协议，保持不变；
//   - 本服务 → Breeze：start / instruction / text / flush / end / cancel。
//     Breeze 的 ws_api.cpp 只认 instruction，收到 instruction_set 会回
//     {"type":"error","message":"unknown type"}；那条错误帧以前还会被原样转给浏览器，
//     于是每一轮的语气指令都被引擎丢掉，朗读永远停在中性。
//
// cfg_scale 只在 start 帧里被读取，会话中途改不了；想换 cfg_scale 只能在没有排队片段时
// 重发一次 start（见 retune）。中途想换表演方向则用 instruction 帧。
type breezeRelay struct {
	upstream *voice.WebSocket
	// seed 与 voiceId 在重发 start 时必须原样带上，否则音色会漂。
	seed     int
	voiceID  string
	hasVoice bool
	// configured 是插件配置里的情绪强度；instruction/cfgScale 是引擎当前实际生效的值。
	configured  float64
	instruction string
	cfgScale    float64
	// idle 表示引擎侧没有排队或正在合成的片段，此状态下重发 start 才安全：
	// ws_api.cpp 的 start 会重新 begin 生成器，正在出声时重开会踩到生成线程。
	idle atomic.Bool
}

// startPayload 组装一次 start 帧；重发时除 instruction 与 cfg_scale 外都保持一致。
func (r *breezeRelay) startPayload() map[string]any {
	payload := map[string]any{
		"type":        "start",
		"instruction": r.instruction,
		"seed":        r.seed,
		"cfg_scale":   r.cfgScale,
		"split_chars": voice.SpeechSplitChars,
	}
	if r.hasVoice {
		payload["voice_id"] = r.voiceID
	}
	return payload
}

func (r *breezeRelay) writeStart() error {
	payload, _ := json.Marshal(r.startPayload())
	return r.upstream.WriteText(payload)
}

// writeInstruction 用官方帧名 instruction 改这一句之后的表演，不碰 cfg_scale。
func (r *breezeRelay) writeInstruction(instruction string) error {
	payload, _ := json.Marshal(map[string]string{"type": "instruction", "instruction": instruction})
	if err := r.upstream.WriteText(payload); err != nil {
		return err
	}
	r.instruction = instruction
	return nil
}

// retune 把这一轮的语气参数换成引擎这边的实际设置，并返回 cfg_scale 是否被改过。
// 需要换 cfg_scale 且引擎空闲时重发 start；引擎正忙时退回 instruction 帧，
// 至少让这一句之后的表演方向换掉，不打断已经在合成的音频。
func (r *breezeRelay) retune(plan speechPlan) (bool, error) {
	scale := requiredCfgScale(r.configured, plan.Emotional, plan.Tag.Name != "")
	if scale != r.cfgScale && r.idle.Load() {
		r.instruction, r.cfgScale = plan.Instruction, scale
		return true, r.writeStart()
	}
	if plan.Instruction != r.instruction {
		return false, r.writeInstruction(plan.Instruction)
	}
	return false, nil
}

func (p *Plugin) handleVoiceStream(writer responseRecorder, request *http.Request) error {
	if !strings.EqualFold(request.Header.Get("Upgrade"), "websocket") {
		return domain.NewRequestError(http.StatusBadRequest, "Expected a WebSocket upgrade")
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
	upstreamURL := p.breeze.WebSocketURL()
	if upstreamURL == "" {
		return domain.NewRequestError(http.StatusServiceUnavailable, "本地语音合成会话不可用。")
	}
	client, err := voice.AcceptWebSocket(writer, request)
	if err != nil {
		return domain.NewRequestError(http.StatusBadRequest, "WebSocket upgrade failed")
	}
	if !p.registerVoiceSocket(client) {
		_ = client.Close()
		return nil
	}
	defer func() {
		p.unregisterVoiceSocket(client)
		_ = client.Close()
	}()

	_ = client.SetReadDeadline(time.Now().Add(15 * time.Second))
	opcode, data, err := client.ReadMessage()
	if err != nil || opcode != 1 {
		return nil
	}
	var start voiceStreamStart
	if err := json.Unmarshal(data, &start); err != nil || start.Type != "start" || utf8.RuneCountInString(start.Instruction) > 1000 {
		writeVoiceStreamError(client, "无效的语音会话启动参数。")
		return nil
	}
	_ = client.SetReadDeadline(time.Time{})
	p.mu.RLock()
	cfg := p.config
	p.mu.RUnlock()
	seed := cfg.Seed
	if start.Seed != nil {
		if *start.Seed < 0 || *start.Seed > 2147483647 {
			writeVoiceStreamError(client, "无效的语音 seed。")
			return nil
		}
		seed = *start.Seed
	}

	dialCtx, cancelDial := context.WithTimeout(request.Context(), 10*time.Second)
	upstream, err := voice.DialWebSocket(dialCtx, upstreamURL)
	cancelDial()
	if err != nil {
		writeVoiceStreamError(client, "无法连接本地语音合成会话。")
		return nil
	}
	defer upstream.Close()

	// 浏览器给的是「默认指令」或「这一轮的语气」，先按 tone 的规则归一化一次：
	// 中性就保持中性默认、cfg 1.0；带情绪就翻成英文表演指导并上引导。
	basePlan := planSpeech(cfg.DefaultInstruction, start.Instruction)
	relay := &breezeRelay{
		upstream:    upstream,
		seed:        seed,
		hasVoice:    p.hasActiveVoice(),
		voiceID:     p.activeVoice,
		configured:  cfg.CfgScale,
		instruction: basePlan.Instruction,
		cfgScale:    requiredCfgScale(cfg.CfgScale, basePlan.Emotional, basePlan.Tag.Name != ""),
	}
	relay.idle.Store(true)
	if err := relay.writeStart(); err != nil {
		writeVoiceStreamError(client, "本地语音合成会话启动失败。")
		return nil
	}

	sampleRate := 24000
	started := false
	for !started {
		opcode, data, err := upstream.ReadMessage()
		if err != nil {
			writeVoiceStreamError(client, "本地语音合成会话启动失败。")
			return nil
		}
		if opcode != 1 {
			continue
		}
		var event breezeStreamEvent
		if json.Unmarshal(data, &event) != nil {
			continue
		}
		switch event.Type {
		case "ready":
			if event.SampleRate > 0 {
				sampleRate = event.SampleRate
			}
		case "started":
			started = true
		case "error":
			message := trimJS(event.Message)
			if message == "" {
				message = "本地语音合成会话启动失败。"
			}
			p.logError("voice.stream_start_failed", diagnostics.Fields{"characterId": p.characterID, "message": message})
			writeVoiceStreamError(client, message)
			return nil
		}
	}

	readyPayload, _ := json.Marshal(map[string]any{
		"type":        "ready",
		"sample_rate": sampleRate,
		"format":      "s16le",
	})
	if err := client.WriteText(readyPayload); err != nil {
		return nil
	}

	clientClosed := make(chan struct{}, 1)
	go func() {
		defer func() { clientClosed <- struct{}{} }()
		sentRunes := 0
		// 本轮的语气参数：收到 instruction_set 时更新，第一段文本之前落到引擎；
		// turnTextSent 表示本轮已经开过口，开口之后 cfg_scale 就改不了了。
		turn := basePlan
		turnTextSent := false
		resetTurn := func() {
			// 一轮结束：下一轮从「没有语气」重新计划，模型没给 tone 就回落到中性默认。
			turn = planSpeech(cfg.DefaultInstruction, "")
			turnTextSent = false
		}
		for {
			opcode, payload, err := client.ReadMessage()
			if err != nil {
				_ = upstream.Close()
				return
			}
			if opcode != 1 {
				writeVoiceStreamError(client, "语音会话只接受 JSON 控制消息。")
				_ = upstream.Close()
				return
			}
			var input voiceStreamInput
			if json.Unmarshal(payload, &input) != nil {
				writeVoiceStreamError(client, "无法识别语音会话消息。")
				continue
			}
			switch input.Type {
			case "text", "flush", "end":
				if input.Type == "text" && utf8.RuneCountInString(input.Text) > 2000 {
					writeVoiceStreamError(client, "单段语音文本过长。")
					continue
				}
				text := input.Text
				if !turnTextSent {
					// 本轮该用多少 cfg_scale 要等语气确定才定得下来，而引擎只在 start 里读它，
					// 所以趁还没开口（队列为空）先把会话调到这一轮该有的强度。
					changed, retuneErr := relay.retune(turn)
					if retuneErr != nil {
						_ = upstream.Close()
						return
					}
					if changed {
						p.logInfo("voice.stream_retuned", diagnostics.Fields{
							"characterId": p.characterID,
							"cfgScale":    relay.cfgScale,
							"emotional":   turn.Emotional,
							"event":       turn.Tag.Name,
						})
					}
					// 情绪标签只插句首一次；正文里已经有标签就不再重复插。
					text = injectEmotionTag(text, emotionTagText(turn.Tag, text))
					if trimJS(text) != "" {
						turnTextSent = true
					}
				}
				sentRunes += utf8.RuneCountInString(text)
				if sentRunes > domain.MessageLimit {
					writeVoiceStreamError(client, "本轮语音文本过长。")
					continue
				}
				forward := map[string]string{"type": input.Type, "text": text}
				forwardBytes, _ := json.Marshal(forward)
				if err := upstream.WriteText(forwardBytes); err != nil {
					_ = upstream.Close()
					return
				}
				// 文本一进引擎就开始排队合成，此时不能再重发 start。
				relay.idle.Store(false)
				if input.Type == "end" {
					sentRunes = 0
					resetTurn()
				}
			case "instruction_set":
				if utf8.RuneCountInString(input.Instruction) > 1000 {
					writeVoiceStreamError(client, "语气描述过长。")
					continue
				}
				turn = planSpeech(cfg.DefaultInstruction, input.Instruction)
				if turnTextSent {
					// 本轮已经开口，cfg_scale 换不了，直接把新的表演方向送进引擎。
					if err := relay.writeInstruction(turn.Instruction); err != nil {
						_ = upstream.Close()
						return
					}
				}
			case "cancel":
				forwardBytes, _ := json.Marshal(map[string]string{"type": "cancel"})
				if err := upstream.WriteText(forwardBytes); err != nil {
					_ = upstream.Close()
					return
				}
				sentRunes = 0
				resetTurn()
			default:
				writeVoiceStreamError(client, "不支持的语音会话消息。")
			}
		}
	}()

	normalizer := voice.NewStreamingSpeechNormalizer(sampleRate)
	for {
		opcode, payload, err := upstream.ReadMessage()
		if err != nil {
			select {
			case <-clientClosed:
				return nil
			default:
			}
			if !errors.Is(err, io.EOF) {
				writeVoiceStreamError(client, "本地语音合成会话已断开。")
			}
			return nil
		}
		if opcode == 2 {
			if normalized := normalizer.Push(payload); len(normalized) > 0 {
				if err := client.WriteBinary(normalized); err != nil {
					_ = upstream.Close()
					return nil
				}
			}
			continue
		}
		if opcode != 1 {
			continue
		}
		var event breezeStreamEvent
		if json.Unmarshal(payload, &event) == nil {
			switch event.Type {
			case "done":
				relay.idle.Store(true)
				if normalized := normalizer.FinishTurn(); len(normalized) > 0 {
					if err := client.WriteBinary(normalized); err != nil {
						_ = upstream.Close()
						return nil
					}
				}
			case "cancelled":
				relay.idle.Store(true)
				normalizer.CancelTurn()
			case "error":
				// 引擎错误不能当普通事件沉默转发：先记结构化日志，再给浏览器一条明确的错误，
				// 前端据此结束这一轮，而不是把 "unknown type" 这类内部消息当正常事件吃掉。
				message := trimJS(event.Message)
				if message == "" {
					message = "本地语音合成引擎报告了一个错误。"
				}
				p.logError("voice.stream_upstream_error", diagnostics.Fields{"characterId": p.characterID, "message": message})
				writeVoiceStreamError(client, message)
				continue
			}
		}
		if err := client.WriteText(payload); err != nil {
			_ = upstream.Close()
			return nil
		}
	}
}
