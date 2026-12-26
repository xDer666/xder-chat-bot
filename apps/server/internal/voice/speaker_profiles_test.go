package voice

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeSpeakerProfilesFixture(t *testing.T, root, body string) string {
	t.Helper()
	directory := filepath.Join(root, "speaker")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatalf("mkdir speaker directory: %v", err)
	}
	path := filepath.Join(directory, "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write profiles fixture: %v", err)
	}
	return path
}

func TestSpeakerProfilesMissingOrCorruptStartsFresh(t *testing.T) {
	root := t.TempDir()
	fresh := NewSpeakerProfiles(root)
	if fresh.data.NextNumber != 1 || fresh.data.Profiles == nil || len(fresh.data.Profiles) != 0 {
		t.Fatalf("missing store should start fresh: next=%d profiles=%v", fresh.data.NextNumber, fresh.data.Profiles)
	}
	if got := fresh.DisplayName("user-1"); got != "" {
		t.Fatalf("DisplayName on empty store = %q", got)
	}
	if match := fresh.Identify(make([]float32, 100)); match != nil {
		t.Fatalf("short audio should not identify a speaker, got %+v", match)
	}

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{not json`},
		{name: "missing profiles field", body: `{"nextNumber":7}`},
		{name: "null profiles", body: `{"nextNumber":7,"profiles":null}`},
		{name: "zero next number", body: `{"nextNumber":0,"profiles":[]}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			writeSpeakerProfilesFixture(t, root, testCase.body)
			service := NewSpeakerProfiles(root)
			if service.data.NextNumber != 1 || service.data.Profiles == nil || len(service.data.Profiles) != 0 {
				t.Fatalf("invalid store should start fresh: next=%d profiles=%v", service.data.NextNumber, service.data.Profiles)
			}
			if got := service.DisplayName("user-1"); got != "" {
				t.Fatalf("DisplayName = %q, want empty", got)
			}
		})
	}
}

func TestSpeakerProfilesLearnNamePersists(t *testing.T) {
	root := t.TempDir()
	path := writeSpeakerProfilesFixture(t, root, `{"nextNumber":3,"profiles":[{"id":"user-1","embedding":[1,0],"samples":2,"updatedAt":"2026-01-01T00:00:00.000Z"},{"id":"user-2","name":"旧名","description":"备注","embedding":[0,1],"samples":5,"updatedAt":"2026-01-01T00:00:00.000Z"}]}`)
	service := NewSpeakerProfiles(root)
	fixed := time.Date(2026, 12, 24, 6, 18, 27, 528000000, time.UTC)
	service.now = func() time.Time { return fixed }

	service.LearnName("user-1", "你好，我叫小明，请多关照")
	if got := service.DisplayName("user-1"); got != "小明" {
		t.Fatalf("user-1 name = %q, want 小明", got)
	}
	if got := service.DisplayName("user-2"); got != "旧名" {
		t.Fatalf("unrelated profile changed: %q", got)
	}
	if got := service.DisplayName("user-9"); got != "" {
		t.Fatalf("unknown profile name = %q, want empty", got)
	}
	if service.data.NextNumber != 3 {
		t.Fatalf("NextNumber = %d, want preserved value 3", service.data.NextNumber)
	}

	reloaded := NewSpeakerProfiles(root)
	if got := reloaded.DisplayName("user-1"); got != "小明" {
		t.Fatalf("persisted user-1 name = %q, want 小明", got)
	}
	if got := reloaded.DisplayName("user-2"); got != "旧名" {
		t.Fatalf("persisted user-2 name = %q, want 旧名", got)
	}
	if len(reloaded.data.Profiles) != 2 {
		t.Fatalf("reloaded profile count = %d, want 2", len(reloaded.data.Profiles))
	}
	if reloaded.data.Profiles[0].UpdatedAt != "2026-12-24T06:18:27.528Z" {
		t.Fatalf("persisted updatedAt = %q", reloaded.data.Profiles[0].UpdatedAt)
	}
	if reloaded.data.Profiles[1].Description != "备注" {
		t.Fatalf("description was not preserved: %q", reloaded.data.Profiles[1].Description)
	}
	if reloaded.data.NextNumber != 3 {
		t.Fatalf("reloaded NextNumber = %d, want 3", reloaded.data.NextNumber)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read persisted profiles: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("persisted profiles are not valid JSON: %s", raw)
	}
	var onDisk speakerProfilesFile
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("decode persisted profiles: %v", err)
	}
	if len(onDisk.Profiles) != 2 || onDisk.Profiles[0].Name != "小明" {
		t.Fatalf("unexpected on-disk profiles: %+v", onDisk.Profiles)
	}

	service.LearnName("user-2", "以后叫我阿明")
	if got := service.DisplayName("user-2"); got != "阿明" {
		t.Fatalf("updated user-2 name = %q, want 阿明", got)
	}
	service.LearnName("user-99", "我叫无名")
	if got := service.DisplayName("user-99"); got != "" || len(service.data.Profiles) != 2 {
		t.Fatalf("unknown speaker must not mutate profiles: name=%q count=%d", got, len(service.data.Profiles))
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "profiles.json" {
		t.Fatalf("speaker directory should contain only profiles.json: entries=%v err=%v", entries, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat profiles.json: %v", err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("profiles.json permissions = %o, want owner-only", info.Mode().Perm())
		}
	}
}

func TestExtractSpeakerName(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{name: "introduction", text: "你好，我叫小明。", want: "小明"},
		{name: "my name is", text: "我的名字是李雷", want: "李雷"},
		{name: "my name called", text: "我的名字叫韩梅梅", want: "韩梅梅"},
		{name: "you can call", text: "你可以叫我阿杰", want: "阿杰"},
		{name: "respectful call", text: "您叫我老王", want: "老王"},
		{name: "just call", text: "就叫我小张", want: "小张"},
		{name: "from now on", text: "以后叫我阿明：谢谢", want: "阿明"},
		{name: "multiple spaces", text: "叫我  alice_01", want: "alice_01"},
		{name: "full-width space", text: "叫我：　小美", want: "小美"},
		{name: "can call without pronoun", text: "可以叫我Tom", want: "Tom"},
		{name: "missing name", text: "我叫", want: ""},
		{name: "unrelated", text: "今天天气不错", want: ""},
		{name: "empty", text: "", want: ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := extractSpeakerName(testCase.text); got != testCase.want {
				t.Fatalf("extractSpeakerName(%q) = %q, want %q", testCase.text, got, testCase.want)
			}
		})
	}
}

func TestSpeakerVectorHelpers(t *testing.T) {
	normalized := normalizeVector([]float32{3, 4})
	if len(normalized) != 2 || math.Abs(normalized[0]-0.6) > 1e-12 || math.Abs(normalized[1]-0.8) > 1e-12 {
		t.Fatalf("normalizeVector([3 4]) = %v", normalized)
	}
	zeros := normalizeVector([]float32{0, 0})
	if len(zeros) != 2 || zeros[0] != 0 || zeros[1] != 0 || math.IsNaN(zeros[0]) {
		t.Fatalf("normalizeVector([0 0]) = %v, want zero vector", zeros)
	}
	normalized64 := normalizeVector([]float64{0, 5})
	if len(normalized64) != 2 || math.Abs(normalized64[1]-1) > 1e-12 {
		t.Fatalf("normalizeVector([]float64{0 5}) = %v", normalized64)
	}
	if empty := normalizeVector([]float32(nil)); len(empty) != 0 {
		t.Fatalf("normalizeVector(nil) = %v, want empty", empty)
	}
	score := cosineSimilarity([]float64{1, 0, 1}, []float64{1, 1})
	if math.Abs(score-1) > 1e-12 {
		t.Fatalf("cosineSimilarity = %v, want 1", score)
	}
}

func TestSpeakerMatchMarshalJSON(t *testing.T) {
	cases := []struct {
		name  string
		match SpeakerMatch
		want  string
	}{
		{
			name:  "finite with name",
			match: SpeakerMatch{ID: "user-1", Label: "用户一", Name: "小明", IsNew: false, Similarity: 0.75},
			want:  `{"id":"user-1","label":"用户一","name":"小明","isNew":false,"similarity":0.75}`,
		},
		{
			name:  "finite without name",
			match: SpeakerMatch{ID: "user-2", Label: "用户二", IsNew: true, Similarity: 0.5},
			want:  `{"id":"user-2","label":"用户二","isNew":true,"similarity":0.5}`,
		},
		{
			name:  "negative infinity",
			match: SpeakerMatch{ID: "user-3", Label: "用户三", IsNew: true, Similarity: math.Inf(-1)},
			want:  `{"id":"user-3","label":"用户三","isNew":true,"similarity":null}`,
		},
		{
			name:  "positive infinity",
			match: SpeakerMatch{ID: "user-4", Label: "用户四", IsNew: false, Similarity: math.Inf(1)},
			want:  `{"id":"user-4","label":"用户四","isNew":false,"similarity":null}`,
		},
		{
			name:  "not a number",
			match: SpeakerMatch{ID: "user-5", Label: "用户五", IsNew: true, Similarity: math.NaN()},
			want:  `{"id":"user-5","label":"用户五","isNew":true,"similarity":null}`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			encoded, err := json.Marshal(testCase.match)
			if err != nil {
				t.Fatalf("json.Marshal(value) returned an error: %v", err)
			}
			if string(encoded) != testCase.want {
				t.Fatalf("json.Marshal(value) = %s, want %s", encoded, testCase.want)
			}
			encodedPointer, err := json.Marshal(&testCase.match)
			if err != nil {
				t.Fatalf("json.Marshal(pointer) returned an error: %v", err)
			}
			if string(encodedPointer) != testCase.want {
				t.Fatalf("json.Marshal(pointer) = %s, want %s", encodedPointer, testCase.want)
			}
		})
	}
}
