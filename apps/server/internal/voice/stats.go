package voice

import (
	"os"
	"path/filepath"
)

// SpeakerProfileCount returns the number of voiceprint profiles in this store.
func (s *SpeakerProfiles) SpeakerProfileCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Profiles)
}

// AudioStoreStats is a lightweight disk summary for plugin health/data pages.
type AudioStoreStats struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Stats counts only WAV files owned by this character audio store.
func (s *AudioStore) Stats() AudioStoreStats {
	if s == nil {
		return AudioStoreStats{}
	}
	entries, err := os.ReadDir(s.directory)
	if err != nil {
		return AudioStoreStats{}
	}
	var out AudioStoreStats
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".wav" {
			continue
		}
		if info, err := entry.Info(); err == nil {
			out.Files++
			out.Bytes += info.Size()
		}
	}
	return out
}
