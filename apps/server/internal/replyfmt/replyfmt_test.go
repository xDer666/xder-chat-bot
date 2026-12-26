package replyfmt

import (
	"reflect"
	"testing"
)

func TestSplitReplySegments(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "splits on double ASCII or full-width bars and drops empty segments",
			raw:  "在呢||又熬夜了？｜｜快去睡",
			want: []string{"在呢", "又熬夜了？", "快去睡"},
		},
		{
			name: "drops leading, repeated and trailing empty segments",
			raw:  "||在呢||||刚睡醒||",
			want: []string{"在呢", "刚睡醒"},
		},
		{
			name: "leaves a reply without a separator unchanged",
			raw:  "  普通的一条消息\n第二行  ",
			want: []string{"  普通的一条消息\n第二行  "},
		},
		{
			name: "empty reply",
			raw:  "",
			want: []string{},
		},
		{
			name: "a single bar is not a delimiter",
			raw:  "a | b",
			want: []string{"a | b"},
		},
		{
			name: "does not split inside inline or fenced code, even before a closing delimiter",
			raw:  "前面 `a || b` 后面||\n```ts\nconst value = a || b;\n```||好的",
			want: []string{"前面 `a || b` 后面", "```ts\nconst value = a || b;\n```", "好的"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitReplySegments(tt.raw)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("SplitReplySegments(%q) = %#v, want %#v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestSplitReplySegmentsPreservesModelPunctuation(t *testing.T) {
	raw := "你好，世界！今天……也想你～\n第二行，不改写；保留标点、空格与换行。"
	got := SplitReplySegments(raw)
	if !reflect.DeepEqual(got, []string{raw}) {
		t.Fatalf("punctuation changed: %#v", got)
	}
}
