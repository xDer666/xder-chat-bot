package voice

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAudioStoreSaveReadRemove(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewAudioStore(dataDir)
	if err != nil {
		t.Fatalf("NewAudioStore: %v", err)
	}
	wav := makeTestWAV(16000, 1, 1, 16, make([]int16, 320)) // 20 ms
	saved, err := store.SaveWAV(wav)
	if err != nil {
		t.Fatalf("SaveWAV: %v", err)
	}
	if !audioIDPattern.MatchString(saved.ID) {
		t.Fatalf("saved ID is not a UUID: %q", saved.ID)
	}
	if saved.ID[14] != '4' {
		t.Fatalf("saved ID is not UUID version 4: %q", saved.ID)
	}
	if saved.DurationMs != 20 {
		t.Fatalf("DurationMs = %d, want 20", saved.DurationMs)
	}

	got, found, err := store.Read(saved.ID)
	if err != nil || !found || !bytes.Equal(got, wav) {
		t.Fatalf("Read did not return the saved WAV: found=%v err=%v len=%d", found, err, len(got))
	}
	directory := filepath.Join(dataDir, "voice-messages")
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != saved.ID+".wav" {
		t.Fatalf("attachment directory should contain only the final WAV: entries=%v err=%v", entries, err)
	}
	if runtime.GOOS != "windows" {
		fileInfo, err := os.Stat(filepath.Join(directory, saved.ID+".wav"))
		if err != nil {
			t.Fatalf("stat audio file: %v", err)
		}
		if fileInfo.Mode().Perm()&0o077 != 0 {
			t.Fatalf("audio file permissions = %o, want owner-only", fileInfo.Mode().Perm())
		}
		dirInfo, err := os.Stat(directory)
		if err != nil {
			t.Fatalf("stat audio directory: %v", err)
		}
		if dirInfo.Mode().Perm()&0o077 != 0 {
			t.Fatalf("audio directory permissions = %o, want owner-only", dirInfo.Mode().Perm())
		}
	}

	store.Remove(saved.ID)
	got, found, err = store.Read(saved.ID)
	if err != nil || found || got != nil {
		t.Fatalf("Read after Remove = (%v, %v, %v), want (nil, false, nil)", got, found, err)
	}
}

func TestAudioStoreValidatesWAVAndDuration(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewAudioStore(dataDir)
	if err != nil {
		t.Fatalf("NewAudioStore: %v", err)
	}
	emptyWAV := makeTestWAV(16000, 1, 1, 16, nil)
	_, err = store.SaveWAV(emptyWAV)
	if err == nil || err.Error() != "语音音频不能为空" {
		t.Fatalf("empty WAV error = %v", err)
	}
	_, err = store.SaveWAV(makeTestWAV(8000, 1, 1, 16, []int16{1}))
	if err == nil || !strings.Contains(err.Error(), "仅支持 16000 / 24000 Hz 单声道 16-bit PCM WAV") {
		t.Fatalf("8 kHz WAV error = %v", err)
	}
	_, err = store.SaveWAV([]byte("not a wav"))
	if err == nil || err.Error() != "不是有效的 WAV 音频" {
		t.Fatalf("invalid WAV error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "voice-messages"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed saves left files behind: entries=%v err=%v", entries, err)
	}

	saved24, err := store.SaveWAV(makeTestWAV(24000, 1, 1, 16, make([]int16, 240))) // 10 ms
	if err != nil {
		t.Fatalf("SaveWAV 24 kHz: %v", err)
	}
	if saved24.DurationMs != 10 {
		t.Fatalf("24 kHz DurationMs = %d, want 10", saved24.DurationMs)
	}
	shadow, err := store.SaveWAV(makeTestWAV(16000, 1, 1, 16, []int16{1}))
	if err != nil {
		t.Fatalf("SaveWAV short clip: %v", err)
	}
	if shadow.DurationMs != 1 {
		t.Fatalf("short clip DurationMs = %d, want minimum 1", shadow.DurationMs)
	}
}

func TestAudioStoreRejectsInvalidIDs(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewAudioStore(dataDir)
	if err != nil {
		t.Fatalf("NewAudioStore: %v", err)
	}
	sentinelPath := filepath.Join(dataDir, "sentinel.wav")
	if err := os.WriteFile(sentinelPath, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	invalidIDs := []string{
		"",
		"not-a-uuid",
		"../sentinel",
		"..\\sentinel",
		"00000000-0000-0000-0000-000000000000/../sentinel",
		"gggggggg-gggg-gggg-gggg-gggggggggggg",
	}
	for _, id := range invalidIDs {
		got, found, err := store.Read(id)
		if err != nil || found || got != nil {
			t.Errorf("Read(%q) = (%v, %v, %v), want (nil, false, nil)", id, got, found, err)
		}
		store.Remove(id)
	}
	got, found, err := store.Read("00000000-0000-0000-0000-000000000000")
	if err != nil || found || got != nil {
		t.Fatalf("Read(absent UUID) = (%v, %v, %v), want (nil, false, nil)", got, found, err)
	}
	store.Remove("00000000-0000-0000-0000-000000000000")
	contents, err := os.ReadFile(sentinelPath)
	if err != nil || string(contents) != "keep" {
		t.Fatalf("path traversal removed or changed the sentinel: contents=%q err=%v", contents, err)
	}
}

func TestNewAudioStoreReportsDirectoryFailure(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := NewAudioStore(blocker); err == nil {
		t.Fatal("NewAudioStore should fail when voice-messages cannot be created")
	}
}
