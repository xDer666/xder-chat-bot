package voiceplugin

// 把「这句话是不是跟她说的」接到转写流程上。
//
// 两件事在这里完成：
//  1. 现算能叫醒她的称呼（物种名 + 人格插件里配的称呼），改完称呼立刻生效；
//  2. 没叫她的话先存一段时间：中间停顿被切成两段时，
//     前半句不会丢，等她被叫醒时一起递过去。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"xder-chat-bot/server/internal/voice"
)

const (
	// 称呼缓存时间：够短，改完称呼马上就生效；够长，不必每句话都读文件。
	gateWordsTTL = 8 * time.Second
	// 没叫她的句子最多攒这么久：再久就说明换了话题，接上去反而突兀。
	gatePendingTTL = 20 * time.Second
	// 攒的句子条数与字数上限，避免她一口气收到一大段背景。
	gatePendingLimit = 4
	gatePendingRunes = 240
)

type gatePending struct {
	text string
	at   time.Time
}

type gateWordsCache struct {
	words []string
	at    time.Time
}

// addressGate 记住每个角色最近的「没说给她听」的话和算好的称呼。
type addressGate struct {
	mu      sync.Mutex
	pending map[string][]gatePending
	words   map[string]gateWordsCache
}

func newAddressGate() *addressGate {
	return &addressGate{
		pending: make(map[string][]gatePending),
		words:   make(map[string]gateWordsCache),
	}
}

// wakeWords 返回能叫醒她的称呼：人格插件里配的称呼优先，物种名兜底。
func (p *Plugin) wakeWords(characterID string) []string {
	now := time.Now()
	p.gate.mu.Lock()
	if cached, ok := p.gate.words[characterID]; ok && now.Sub(cached.at) < gateWordsTTL {
		p.gate.mu.Unlock()
		return cached.words
	}
	p.gate.mu.Unlock()

	words := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)
	add := func(word string) {
		trimmed := strings.TrimSpace(word)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		words = append(words, trimmed)
	}
	// 物种名放在最前面：它是底层名，永远能叫醒她。
	if character, err := p.options.Store.GetCharacter(characterID); err == nil && character != nil {
		add(character.Name)
	}
	for _, alias := range p.personaAliases(characterID) {
		add(alias)
	}

	p.gate.mu.Lock()
	p.gate.words[characterID] = gateWordsCache{words: words, at: now}
	p.gate.mu.Unlock()
	return words
}

// personaAliases 读人格插件当前的称呼列表；读不到就返回空，不影响主流程。
func (p *Plugin) personaAliases(characterID string) []string {
	path := filepath.Join(p.options.DataDir, "plugins", "iterative-persona", "state.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var state struct {
		Persona struct {
			Aliases []string `json:"aliases"`
			Primary string   `json:"primary"`
		} `json:"persona"`
	}
	if json.Unmarshal(raw, &state) != nil {
		return nil
	}
	aliases := make([]string, 0, len(state.Persona.Aliases)+1)
	aliases = append(aliases, state.Persona.Aliases...)
	if state.Persona.Primary != "" {
		aliases = append(aliases, state.Persona.Primary)
	}
	return aliases
}

// judge 判断一段转写该不该交给她，并把之前攒下的前半句接上。
// 返回的文字在需要时已经合并好，调用方直接用即可。
func (p *Plugin) judge(characterID string, text string, speaker *voice.SpeakerMatch, sheAsked bool) (bool, string, string) {
	decision := voice.Judge(voice.GateInput{
		Text:     text,
		Words:    p.wakeWords(characterID),
		Speaker:  speaker,
		OwnerID:  p.speakers.OwnerID(),
		SheAsked: sheAsked,
	})

	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	now := time.Now()
	pending := p.gate.pending[characterID]
	fresh := pending[:0]
	for _, item := range pending {
		if now.Sub(item.at) <= gatePendingTTL {
			fresh = append(fresh, item)
		}
	}
	pending = fresh

	if !decision.Addressed {
		// 只在认得出是主人时才攒：别人的闲聊不该混进她的上下文。
		otherSpeaker := speaker != nil && speaker.ID != "" && !speaker.IsNew && p.speakers.OwnerID() != "" && speaker.ID != p.speakers.OwnerID()
		if !otherSpeaker {
			pending = append(pending, gatePending{text: text, at: now})
			if len(pending) > gatePendingLimit {
				pending = pending[len(pending)-gatePendingLimit:]
			}
		}
		p.gate.pending[characterID] = pending
		return false, text, decision.Reason
	}

	combined := text
	if len(pending) > 0 {
		parts := make([]string, 0, len(pending)+1)
		for _, item := range pending {
			parts = append(parts, item.text)
		}
		parts = append(parts, text)
		joined := strings.Join(parts, "，")
		if runes := []rune(joined); len(runes) > gatePendingRunes {
			joined = string(runes[len(runes)-gatePendingRunes:])
		}
		combined = joined
	}
	delete(p.gate.pending, characterID)
	return true, combined, decision.Reason
}
