// Package wakeword 把称呼转成关键词检测模型能认的拼音音素串。
//
// 分成独立包是有意的：这段逻辑是纯计算，不依赖语音引擎，可以单独测试，
// 也不会因为引用了 cgo 语音库而让测试必须加载本地动态库。
package wakeword

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mozillazg/go-pinyin"
)

// finals 修正拼音库与模型 token 表之间的写法差异：
// 拼音库里 ü 系韵母写作 ǖ/ǘ/ǚ/ǜ，模型 tokens 里统一用 u 系。
var finals = strings.NewReplacer(
	"ǖ", "ū", "ǘ", "ú", "ǚ", "ǔ", "ǜ", "ù",
	"ü", "u",
)

// initials 按长度从长到短排列，保证 zh/ch/sh 先于 z/c/s 匹配。
// y 和 w 也当作声母：模型 tokens 把「望」编码成 “w àng”，
// 而拼音库把它们当成隔音字母，声母位返回空，所以这里统一按声母处理。
var initials = []string{"zh", "ch", "sh", "b", "p", "m", "f", "d", "t", "n", "l", "g", "k", "h", "j", "q", "x", "r", "z", "c", "s", "y", "w"}

// splitSyllable 把一个带声调符号的完整音节拆成声母与韵母。
// 只认 ASCII 声母，所以按字节切分是安全的；声调符号一定落在韵母上。
func splitSyllable(syllable string) (string, string) {
	lower := strings.ToLower(syllable)
	for _, candidate := range initials {
		if strings.HasPrefix(lower, candidate) && len(lower) > len(candidate) {
			return candidate, syllable[len(candidate):]
		}
	}
	return "", syllable
}

// Line 把一个称呼转成一行关键词：拼音音素序列 + @原词。
// 模型 tokens.txt 是音素级的（声母一个 token、带声调韵母一个 token），
// 例如「周望军」是 “zh ōu w àng j ūn”。词里出现无法转换的字符时返回错误，
// 调用方应跳过该词，而不是生成一条永远唤不醒的规则。
func Line(word string) (string, error) {
	trimmed := strings.TrimSpace(word)
	if trimmed == "" {
		return "", errors.New("称呼为空")
	}
	args := pinyin.NewArgs()
	args.Style = pinyin.Tone // 带声调符号的完整音节，例如 “wàng”
	syllables := pinyin.Pinyin(trimmed, args)
	if len(syllables) == 0 {
		return "", fmt.Errorf("称呼 %q 无法转换成拼音", trimmed)
	}
	tokens := make([]string, 0, len(syllables)*2)
	for index, readings := range syllables {
		if len(readings) == 0 || strings.TrimSpace(readings[0]) == "" {
			return "", fmt.Errorf("称呼 %q 的第 %d 个字没有可用的拼音", trimmed, index+1)
		}
		initial, final := splitSyllable(strings.TrimSpace(readings[0]))
		if initial != "" {
			tokens = append(tokens, initial)
		}
		tokens = append(tokens, finals.Replace(final))
	}
	return strings.Join(tokens, " ") + " @" + trimmed, nil
}

// Lines 把若干称呼转成关键词文件内容：逐个转换，跳过失败的词，
// 去重后至少保留一行才算成功。
func Lines(words []string) (string, error) {
	lines := make([]string, 0, len(words))
	seen := make(map[string]struct{}, len(words))
	for _, word := range words {
		trimmed := strings.TrimSpace(word)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		line, err := Line(trimmed)
		if err != nil {
			continue
		}
		seen[trimmed] = struct{}{}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", errors.New("没有可用于唤醒的称呼")
	}
	return strings.Join(lines, "\n") + "\n", nil
}
