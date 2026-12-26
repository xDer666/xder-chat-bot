package voice

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"

	"xder-chat-bot/server/internal/domain"
)

var (
	_ domain.VoiceAudioStorage = (*AudioStore)(nil)

	audioIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// AudioStore keeps playable WAV attachments under <dataDir>/voice-messages.
type AudioStore struct {
	directory string
}

// NewAudioStore prepares the owner-only attachment directory.
func NewAudioStore(dataDir string) (*AudioStore, error) {
	directory := filepath.Join(dataDir, "voice-messages")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("无法创建语音文件目录：%w", err)
	}
	return &AudioStore{directory: directory}, nil
}

// SaveWAV validates and atomically stores a non-empty 16/24 kHz PCM WAV file.
func (s *AudioStore) SaveWAV(wav []byte) (domain.MessageAudio, error) {
	decoded, err := DecodePCM16WAV(wav, 16000, 24000)
	if err != nil {
		return domain.MessageAudio{}, err
	}
	if len(decoded.Samples) == 0 {
		return domain.MessageAudio{}, errors.New("语音音频不能为空")
	}
	id, err := newAudioID()
	if err != nil {
		return domain.MessageAudio{}, err
	}
	destination := filepath.Join(s.directory, id+".wav")
	temporary := filepath.Join(s.directory, id+".tmp")
	if err := writeAtomicFile(destination, temporary, wav); err != nil {
		return domain.MessageAudio{}, fmt.Errorf("保存语音文件失败：%w", err)
	}
	durationMs := int(math.Round(float64(len(decoded.Samples)) / float64(decoded.SampleRate) * 1000))
	if durationMs < 1 {
		durationMs = 1
	}
	return domain.MessageAudio{ID: id, DurationMs: durationMs}, nil
}

// Read returns (nil, false, nil) for malformed, missing, or non-file IDs.
func (s *AudioStore) Read(id string) ([]byte, bool, error) {
	if !audioIDPattern.MatchString(id) {
		return nil, false, nil
	}
	data, err := os.ReadFile(filepath.Join(s.directory, id+".wav"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("读取语音文件失败：%w", err)
	}
	return data, true, nil
}

// Remove is a best-effort deletion; malformed IDs never reach the filesystem.
func (s *AudioStore) Remove(id string) {
	if !audioIDPattern.MatchString(id) {
		return
	}
	_ = os.Remove(filepath.Join(s.directory, id+".wav"))
}

// newAudioID returns a random lowercase RFC 4122 version 4 UUID.
func newAudioID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成语音文件标识失败：%w", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	var text [36]byte
	hex.Encode(text[0:8], raw[0:4])
	text[8] = '-'
	hex.Encode(text[9:13], raw[4:6])
	text[13] = '-'
	hex.Encode(text[14:18], raw[6:8])
	text[18] = '-'
	hex.Encode(text[19:23], raw[8:10])
	text[23] = '-'
	hex.Encode(text[24:36], raw[10:16])
	return string(text[:]), nil
}
