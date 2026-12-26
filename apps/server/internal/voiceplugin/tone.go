package voiceplugin

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"xder-chat-bot/server/internal/voice"
)

// 本文件把「模型给的语气」翻成 Breeze 真正吃得下的三种东西：英文表演指导、
// 内联情绪标签、以及这一轮该用的 cfg_scale。依据是 Breeze 官方文档与源码：
//
//   - cfg_scale 默认 1.0，README 说明 1.0 的含义是「关闭引导」（disables it）。
//     这时语气指令与情绪标签都只是建议，模型通常照普通朗读走，这正是「没有感情」的根因。
//   - README「Vocal events」：内联标签 (laugh)/(sigh)/(cough)/(clears throat)
//     （中文侧 [笑]/[叹气]）一般要 cfg_scale 2 到 3 才真正出声音，因为引导才是把输出
//     推离中性朗读的力量；代价是该区间会有轻微粗糙感，所以「需要事件的句子升到 2-3，
//     普通句子回落到 1.0」。
//   - docs/server.md：instruction 在没有参考音色时是「音色描述」，带 voice_id/参考音色时
//     是「这一句的表演指导」。我们始终带 voice_id，所以中文语气词必须翻成英文表演指导，
//     而不是原样塞给引擎。
//   - apps/server/ws_api.cpp：cfg_scale 只在 start 帧里读取，会话中途改不了；
//     中途改语气用的是 instruction 帧（详见 speech_stream.go 的 breezeRelay）。
//
// 本地实测（tts-ab）：cfg=2.5 相对 cfg=1 时长 +24.7%，基频起伏反而从 8.48 半音降到
// 4.03 半音，cfg=3 又落在两者之间——也就是说 cfg 不是单调的「越大越夸张」。所以这里
// 只决定「要不要开引导」，强度完全交给插件配置（默认 2.5），不按情绪去猜曲线。

const (
	// minCfgScale 与 maxCfgScale 是官方可用区间：低于 1 表示关闭引导，超过 3 会明显发劈。
	minCfgScale = 1.0
	maxCfgScale = 3.0
	// defaultEmotionalCfgScale 是插件配置的默认值，取官方推荐区间 2 到 3 的中部。
	defaultEmotionalCfgScale = 2.5
	// neutralCfgScale 是普通中性朗读用的值：官方默认 1.0 等于关闭引导，最平滑也最省算力。
	neutralCfgScale = 1.0
	// eventCfgFloor 是要出内联事件标签时的下限：官方说明事件一般需要 2 到 3 才会触发。
	// 配置被调到 1.x 时也不能让标签变成空响。
	eventCfgFloor = 2.0
	// maxDirectionRunes 限制落进英文表演指导的自由文本长度，避免把整段吐槽塞进指令。
	maxDirectionRunes = 80
)

// speechPlan 是一次合成要用的语气参数。
type speechPlan struct {
	// Instruction 是送进 Breeze 的表演指导（带 voice_id 时它就是「这一句怎么演」）。
	Instruction string
	// Emotional 表示这一轮需要引导，只有它才会把 cfg_scale 抬到配置值。
	Emotional bool
	// Tag 是这一轮要插入正文的发声事件，Name 为空表示不插。
	Tag emotionEvent
}

// planSpeech 把这一轮的语气翻成语气参数。
//   - tone 为空或本身就是中性朗读（例如「平静」「natural」）时，沿用配置里的中性默认指令，
//     并且不上引导——普通句子没必要付粗糙感和双倍算力的代价。
//   - 其余情况一律视为「带表演的一轮」：翻成英文表演指导，并找出要插的内联标签。
func planSpeech(defaultInstruction, tone string) speechPlan {
	neutral := trimJS(defaultInstruction)
	if neutral == "" {
		neutral = voice.Defaults.Instruction
	}
	raw := trimJS(tone)
	if raw == "" || isNeutralInstruction(raw) {
		return speechPlan{Instruction: neutral}
	}
	return speechPlan{Instruction: deliveryDirection(raw), Emotional: true, Tag: emotionEventFor(raw)}
}

// requiredCfgScale 决定这一轮真正送进引擎的 cfg_scale。
//
// 判定规则（依据官方 README「Vocal events」）：
//  1. 这一轮带情绪表演指令，或正文里有（或要插）情绪标签 → 用配置值，默认 2.5；
//  2. 普通的、中性的句子 → 回落到 1.0，既不粗糙也不多花一倍的生成时间；
//  3. 配置值低于 2 但这一轮要出内联标签时，抬到官方给的事件下限 2.0。
//
// 注意不要按「情绪越强 cfg 越高」去调：实测 2.5 比 1.0 更慢更平（时长 +24.7%、基频起伏
// 8.48 → 4.03 半音），cfg=3 又落在中间，它不是单调的强度旋钮。
func requiredCfgScale(configured float64, emotional bool, hasEvent bool) float64 {
	if !emotional {
		return neutralCfgScale
	}
	scale := configured
	if scale < minCfgScale || scale > maxCfgScale {
		// 配置越界（旧数据或被手改过）时用默认值兜底，不让引擎收到非法值。
		scale = defaultEmotionalCfgScale
	}
	if hasEvent && scale < eventCfgFloor {
		scale = eventCfgFloor
	}
	return scale
}

// neutralTones 是「普通朗读」这一类语气的判定表。这里用整串或包含匹配，
// 但只在没有命中任何具体情绪词之后才生效，避免把「平静地说着哭着」误判成中性。
var neutralTones = []string{
	"中性", "普通", "自然", "平静", "平淡", "正常", "日常", "平常",
	"neutral", "natural", "normal", "plain", "plainly",
	"speak clearly and naturally", "clearly and naturally", "speak naturally",
}

// isNeutralInstruction 判定一段语气描述是不是「普通中性朗读」。
func isNeutralInstruction(text string) bool {
	normalized := normalizeTone(text)
	if normalized == "" {
		return true
	}
	if _, ok := matchDeliveryDirection(normalized); ok {
		// 命中具体情绪词就是带表演的，哪怕句子里也带着「平静」「自然」。
		return false
	}
	for _, marker := range neutralTones {
		if normalized == marker || strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

// deliveryDirectionRule 是一条「语气词 → 英文表演指导」的映射。
type deliveryDirectionRule struct {
	Keywords  []string
	Direction string
}

// deliveryDirections 是语气映射表，覆盖 20 种常见情绪，风格参照官方示例
// "Speak slowly with a restrained, serious tone."。
// 匹配按表内顺序进行，先命中先返回，所以更具体、更强烈的情绪排在前面
// （哭腔先于笑，冷笑先于笑，撒娇先于温柔）：这样「委屈得快哭了」不会只吃到「哭」、
// 「冷笑」也不会被泛化的「笑」抢先命中。
var deliveryDirections = []deliveryDirectionRule{
	{
		Keywords:  []string{"哭腔", "哽咽", "抽泣", "想哭", "快哭了", "带着哭", "哭", "crying", "teary", "on the verge of tears"},
		Direction: "Speak with a thick, trembling voice, close to tears, catching on the words.",
	},
	{
		Keywords:  []string{"嘲讽", "讽刺", "冷笑", "揶揄", "sarcastic", "sardonic", "mocking"},
		Direction: "Speak with a cool, sardonic edge.",
	},
	{
		Keywords:  []string{"大笑", "笑出声", "笑死", "哈哈", "笑着说", "笑", "laugh", "chuckle", "giggl"},
		Direction: "Speak while laughing, bright and unguarded, letting the laughter sit in the voice.",
	},
	{
		Keywords:  []string{"叹气", "唉", "无奈", "认命", "sigh", "resigned", "weary"},
		Direction: "Speak with a slow, audible sigh behind the words, tired and resigned.",
	},
	{
		Keywords:  []string{"气声", "耳语", "悄悄话", "压低声音", "小声", "whisper", "hushed", "breathy"},
		Direction: "Speak in a breathy, hushed whisper.",
	},
	{
		Keywords:  []string{"犹豫", "吞吞吐吐", "欲言又止", "结巴", "hesitat", "halting"},
		Direction: "Speak hesitantly, with small pauses, as if choosing each word.",
	},
	{
		Keywords:  []string{"撒娇", "黏人", "粘人", "甜甜", "软软", "coax", "clingy", "whiny"},
		Direction: "Speak in a soft, coaxing, playful tone, drawing the syllables out.",
	},
	{
		Keywords:  []string{"害羞", "羞涩", "脸红", "不好意思", "羞", "shy", "bashful", "embarrassed"},
		Direction: "Speak softly with a shy, hesitant tone, as if a little embarrassed.",
	},
	{
		Keywords:  []string{"委屈", "难过", "伤心", "失落", "低落", "沮丧", "sad", "hurt", "downcast", "gloomy"},
		Direction: "Speak quietly with a hurt, subdued tone, holding the words back.",
	},
	{
		Keywords:  []string{"生气", "恼怒", "不满", "烦躁", "气鼓鼓", "凶", "angry", "irritated", "annoyed"},
		Direction: "Speak with a sharp, clipped, irritated tone, pressing the words out.",
	},
	{
		Keywords:  []string{"兴奋", "开心", "高兴", "激动", "雀跃", "happy", "excited", "cheerful", "thrilled"},
		Direction: "Speak brightly and quickly with an excited, lively tone.",
	},
	{
		Keywords:  []string{"温柔", "体贴", "宠溺", "心疼", "关心", "gentle", "tender", "warm"},
		Direction: "Speak softly and slowly with a warm, tender tone.",
	},
	{
		Keywords:  []string{"困倦", "犯困", "疲惫", "好累", "没精神", "sleepy", "drowsy", "tired"},
		Direction: "Speak slowly and drowsily, low and sleepy, letting the words trail.",
	},
	{
		Keywords:  []string{"严肃", "认真", "冷静", "沉着", "严肃地", "serious", "restrained", "composed"},
		Direction: "Speak slowly with a restrained, serious tone.",
	},
	{
		Keywords:  []string{"惊讶", "吃惊", "意外", "震惊", "surprised", "startled", "astonished"},
		Direction: "Speak with a startled lift, the words pitching up in surprise.",
	},
	{
		Keywords:  []string{"害怕", "紧张", "不安", "心慌", "发抖", "afraid", "nervous", "uneasy"},
		Direction: "Speak in a hushed, unsteady tone, as if on edge.",
	},
	{
		Keywords:  []string{"调皮", "俏皮", "打趣", "坏笑", "逗你", "teasing", "mischievous", "playful"},
		Direction: "Speak in a light, teasing, mischievous tone.",
	},
	{
		Keywords:  []string{"得意", "骄傲", "炫耀", "自豪", "smug", "proud", "showy"},
		Direction: "Speak with a smug, pleased tone, a little showy.",
	},
	{
		Keywords:  []string{"焦急", "着急", "急切", "催促", "anxious", "hurried", "urgent"},
		Direction: "Speak quickly and urgently, with an anxious edge.",
	},
	{
		Keywords:  []string{"期待", "好奇", "憧憬", "curious", "expectant", "hopeful"},
		Direction: "Speak with a bright, curious, expectant tone.",
	},
	{
		Keywords:  []string{"嘲讽", "讽刺", "冷笑", "揶揄", "sarcastic", "sardonic", "mocking"},
		Direction: "Speak with a cool, sardonic edge.",
	},
	{
		Keywords:  []string{"安心", "放松", "舒服", "惬意", "relaxed", "contented", "calm"},
		Direction: "Speak calmly and softly with a relaxed, contented tone.",
	},
	{
		Keywords:  []string{"暧昧", "撩", "勾人", "耳鬓", "flirty", "intimate", "sultry"},
		Direction: "Speak in a low, teasing, intimate tone, close to the ear.",
	},
	{
		Keywords:  []string{"尴尬", "别扭", "不知所措", "awkward", "sheepish"},
		Direction: "Speak with an awkward, halting tone, unsure how to go on.",
	},
	{
		Keywords:  []string{"咳嗽", "咳嗽着", "呛", "cough"},
		Direction: "Speak with a raw, throaty tone, as if fighting a cough.",
	},
	{
		Keywords:  []string{"清嗓", "清嗓子", "clears throat"},
		Direction: "Speak after clearing the throat, composed and a little formal.",
	},
}

// matchDeliveryDirection 在映射表里找第一个命中的表演指导。
func matchDeliveryDirection(normalized string) (string, bool) {
	for _, rule := range deliveryDirections {
		for _, keyword := range rule.Keywords {
			if strings.Contains(normalized, keyword) {
				return rule.Direction, true
			}
		}
	}
	return "", false
}

// deliveryDirection 把 tone 翻成英文表演指导，风格参照官方示例。
// 两种情况不在词表里也不该被改写：
//   - 已经写成英文整句的（例如用户自己在设置里填的表演指导），它本身就是 delivery
//     direction，原文照用；
//   - 中文这类自由情绪词，塞进一句标准描述里，至少让引擎知道「这一句要演」。
func deliveryDirection(tone string) string {
	original := trimJS(tone)
	if looksEnglish(original) && len(strings.Fields(original)) >= 4 {
		return ensureSentence(original)
	}
	normalized := normalizeTone(tone)
	if direction, ok := matchDeliveryDirection(normalized); ok {
		return direction
	}
	if looksEnglish(original) {
		return ensureSentence(original)
	}
	wrapped := clipRunes(sanitizeDirectionText(normalized), maxDirectionRunes)
	return fmt.Sprintf("Speak with the tone of \"%s\", keeping the delivery natural and expressive.", wrapped)
}

// emotionEvent 是一种可以由内联标签触发的发声事件（官方 README「Vocal events」）。
// English 都取自官方词表或官方认可的自由词表写法；Chinese 只在官方给出中文对应时才填
// （目前只有 [笑] 与 [叹气]），其余事件在中文正文里也用英文标签，文档说明标签词表是自由
// 形式、模型是按描述性写法训练的。
type emotionEvent struct {
	Name     string
	English  string
	Chinese  string
	Keywords []string
}

// emotionEvents 是语气 → 内联标签的映射：笑、叹气、哭、气声、犹豫、咳嗽、清嗓、抽气。
// 只挑 tone 里明确出现的事件，正文没有对应动作时不硬加。
var emotionEvents = []emotionEvent{
	{Name: "laugh", English: "(laugh)", Chinese: "[笑]", Keywords: []string{"笑", "哈哈", "laugh", "chuckle", "giggl"}},
	{Name: "sigh", English: "(sigh)", Chinese: "[叹气]", Keywords: []string{"叹气", "唉", "sigh"}},
	{Name: "crying", English: "(crying)", Keywords: []string{"哭", "哽咽", "抽泣", "cry", "sob", "teary"}},
	{Name: "whisper", English: "(whispering)", Keywords: []string{"气声", "耳语", "悄悄话", "压低声音", "whisper", "hushed", "breathy"}},
	{Name: "hesitate", English: "(hesitating)", Keywords: []string{"犹豫", "吞吞吐吐", "欲言又止", "结巴", "hesitat"}},
	{Name: "cough", English: "(cough)", Keywords: []string{"咳嗽", "咳", "cough"}},
	{Name: "clears-throat", English: "(clears throat)", Keywords: []string{"清嗓", "clears throat"}},
	{Name: "gasp", English: "(gasp)", Keywords: []string{"抽气", "倒抽", "倒吸", "gasp"}},
}

// tagSuppressors 是「语气里出现这些词就不要插笑/叹气标签」的排除表。
// 冷笑、讽刺这类语气本身就靠表演指导表达，硬插 (laugh) 会出一个不合时宜的亮笑。
var tagSuppressors = []string{"冷笑", "嘲讽", "讽刺", "揶揄", "sarcastic", "sardonic", "mocking"}

// emotionEventFor 找出语气里对应的发声事件，没有则返回零值。
func emotionEventFor(tone string) emotionEvent {
	normalized := normalizeTone(tone)
	for _, suppressed := range tagSuppressors {
		if strings.Contains(normalized, suppressed) {
			return emotionEvent{}
		}
	}
	for _, event := range emotionEvents {
		for _, keyword := range event.Keywords {
			if strings.Contains(normalized, keyword) {
				return event
			}
		}
	}
	return emotionEvent{}
}

// emotionTagText 选出这条正文该用的标签写法：中文正文优先用官方中文标签，
// 其余用英文自由词表标签。
func emotionTagText(event emotionEvent, text string) string {
	if event.English == "" {
		return ""
	}
	if event.Chinese != "" && hasCJK(text) {
		return event.Chinese
	}
	return event.English
}

// injectEmotionTag 在正文开头插入这一轮的情绪标签。
// 插句首而不是句中：Breeze 按句切分后成段合成，句首标签会跟着第一句一起进去，
// 插在中间会把一句话切成两段，破坏语气连续性；句尾则会让笑声落在不该停顿的地方。
// 正文里已经有同类标签时不重复插（可能是模型自己写的，也可能是上一轮残留）。
func injectEmotionTag(text, tag string) string {
	if tag == "" || trimJS(text) == "" {
		return text
	}
	if containsEmotionTag(text) {
		return text
	}
	first, _ := utf8.DecodeRuneInString(text)
	if first < utf8.RuneSelf && (unicode.IsLetter(first) || unicode.IsDigit(first)) {
		// 英文正文加个空格，避免标签和单词黏成一个 token。
		return tag + " " + text
	}
	return tag + text
}

// containsEmotionTag 判断正文里是否已经有情绪标签。
func containsEmotionTag(text string) bool {
	return stripEmotionTags(text) != text
}

// emotionTagPattern 认出官方可靠标签与本包可能注入的自由词表标签。
// 剥离展示文本（例如语音条副标题、通话字幕）时用它，标签只给合成用。
var emotionTagPattern = compileEmotionTagPattern()

func compileEmotionTagPattern() *regexp.Regexp {
	tags := []string{
		"(clears throat)", "(breathing heavily)", "(nervous chuckle)",
		"(laugh)", "(sigh)", "(cough)", "(crying)", "(whispering)", "(hesitating)", "(gasp)", "(sniffling)",
		"[叹气]", "[咳嗽]", "[笑]", "[哭]",
	}
	quoted := make([]string, 0, len(tags))
	for _, tag := range tags {
		quoted = append(quoted, regexp.QuoteMeta(tag))
	}
	return regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
}

// stripEmotionTags 去掉正文里的情绪标签，留给展示侧使用：标签是合成指令，不该出现在
// 语音条文本或字幕里。
func stripEmotionTags(text string) string {
	if text == "" {
		return text
	}
	stripped := emotionTagPattern.ReplaceAllString(text, "")
	if stripped == text {
		return text
	}
	return strings.TrimLeft(stripped, " ")
}

// normalizeTone 统一大小写、首尾空白与句末标点，供词表匹配使用。
func normalizeTone(text string) string {
	trimmed := strings.ToLower(trimJS(text))
	trimmed = strings.TrimRight(trimmed, "。．.!！?？~～ 	")
	return strings.Join(strings.Fields(trimmed), " ")
}

// ensureSentence 保证英文表演指导以句号结尾，和官方示例保持一致。
func ensureSentence(text string) string {
	trimmed := trimJS(text)
	if trimmed == "" {
		return trimmed
	}
	last, _ := utf8.DecodeLastRuneInString(trimmed)
	if strings.ContainsRune(".!?。！？", last) {
		return trimmed
	}
	return trimmed + "."
}

// sanitizeDirectionText 去掉会破坏英文句子的引号与反斜杠。
func sanitizeDirectionText(text string) string {
	replaced := strings.ReplaceAll(text, "\"", "")
	return strings.ReplaceAll(replaced, "\\", "")
}

// clipRunes 按字符截断，超出部分用省略号收尾。
func clipRunes(text string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}

// hasCJK 判断一段文字里有没有汉字，用来决定用中文标签还是英文标签。
func hasCJK(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// looksEnglish 判断一段语气文本是不是已经用英文写成：英文整句可以直接当表演指导，
// 中文这类自由情绪词就必须包一层英文描述。
func looksEnglish(text string) bool {
	hasLetter := false
	for _, r := range text {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return false
		}
		if r < utf8.RuneSelf && unicode.IsLetter(r) {
			hasLetter = true
		}
	}
	return hasLetter
}
