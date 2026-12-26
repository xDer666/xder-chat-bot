package voiceplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/plugin"
)

const speakerUpdateToolName = "voice_update_speaker"

type speakerUpdateArguments struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

func (p *Plugin) registerSpeakerTools(c *plugin.Context) {
	schema := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"有明确依据的当前说话人姓名，1–24 个文字、字母、数字、下划线、点、连字符或中间点；可用于给匿名档案填写姓名，已有不同姓名时不可覆盖。"},"description":{"type":"string","description":"当前说话人的人物简介、关系或稳定相处印象，最多 300 个字符。可首次写入，也可按新确认的信息再次修订；传入后整体替换旧简介，省略则保持原值，空字符串表示用户明确要求清空。更新前请参考系统提供的已有声纹简介并保留仍准确的内容。"}},"additionalProperties":false}`)
	c.AddTool(plugin.Tool{
		Name:        speakerUpdateToolName,
		Title:       "更新当前声纹的人物信息",
		Description: "写入或修订本轮语音消息对应的当前说话人本机声纹人物资料。只有当前或历史对话有明确依据，或对方明确要求记住、更新、纠正印象时才调用：匿名档案可写入已确认的姓名和初始简介；无论是否已有姓名，都可根据新确认的事实、关系变化或稳定相处印象再次修改简介；不要凭声音、语气、猜测或讨好编造。简介传入新值会整体替换旧值，应先对照系统给出的已有简介，保留仍准确内容再合并或纠正；仅当对方明确要求清空某项印象时传空字符串。姓名只有匿名档案可填写，已有不同姓名不可覆盖。工具由宿主绑定当前人物和当前说话人，不能修改其他声纹，也不能改声纹向量、样本、编号、合并别名或删除档案。成功只返回该档案的公开编号、标签、姓名、简介与更新时间，不返回向量。",
		InputSchema: schema,
		Handler:     p.updateCurrentSpeaker,
	})
}

func (p *Plugin) updateCurrentSpeaker(ctx context.Context, raw json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var args speakerUpdateArguments
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return "", fmt.Errorf("invalid speaker update arguments: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", errors.New("speaker update arguments must be one JSON object")
	}
	if args.Name == nil && args.Description == nil {
		return "", errors.New("至少需要提供 name 或 description")
	}
	scope, ok := plugin.ToolCallContextFrom(ctx)
	if !ok || strings.TrimSpace(scope.SpeakerID) == "" {
		return "", errors.New("这个工具只能在本轮带有声纹标签的语音消息中更新当前说话人；当前回合没有可修改的声纹")
	}
	p.mu.RLock()
	active, voiceprintEnabled := p.active, p.config.VoiceprintEnabled
	characterID, speakers := p.characterID, p.speakers
	p.mu.RUnlock()
	if !active || !voiceprintEnabled || speakers == nil {
		return "", errors.New("当前人物的声纹识别未启用或语音插件未运行")
	}
	if scope.CharacterID != "" && scope.CharacterID != characterID {
		return "", errors.New("声纹工具的人物作用域不匹配")
	}
	info, err := speakers.UpdateSpeakerProfile(scope.SpeakerID, args.Name, args.Description)
	if err != nil {
		p.logWarn("voice.speaker_update_failed", diagnostics.Fields{"characterId": characterID, "speakerId": scope.SpeakerID, "error": err.Error()})
		return "", err
	}
	fields := diagnostics.Fields{"characterId": characterID, "speakerId": info.ID, "nameChanged": args.Name != nil, "descriptionChanged": args.Description != nil}
	if args.Description != nil {
		fields["descriptionChars"] = len([]rune(info.Description))
	}
	p.logInfo("voice.speaker_updated", fields)
	encoded, err := json.Marshal(map[string]any{"updated": true, "speaker": info})
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
