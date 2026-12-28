package wakeword

import (
	"strings"
	"testing"
)

func TestLine(t *testing.T) {
	cases := map[string]string{
		"大肥鱼": "d à f éi y ú @大肥鱼",
		"肥鱼":  "f éi y ú @肥鱼",
		"鲸鲸":  "j īng j īng @鲸鲸",
		"周望军": "zh ōu w àng j ūn @周望军",
	}
	for word, want := range cases {
		got, err := Line(word)
		if err != nil {
			t.Fatalf("%s: %v", word, err)
		}
		if got != want {
			t.Fatalf("%s = %q, want %q", word, got, want)
		}
	}
}

func TestLinesSkipsUnconvertible(t *testing.T) {
	got, err := Lines([]string{"肥鱼", "", "肥鱼", "🙂"})
	if err != nil {
		t.Fatalf("Lines: %v", err)
	}
	if strings.Count(got, "@") != 1 || !strings.HasPrefix(got, "f éi y ú @肥鱼") {
		t.Fatalf("Lines = %q", got)
	}
}