package voice

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"xder-chat-bot/server/internal/domain"
)

const (
	speakerModelFile = "3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx"
	// Calibrated against this local CAM++ voiceprint set: the same speaker's
	// short/quiet utterances scored as low as ~0.37. Matching accepts those,
	// learning updates the centroid at a slightly stricter score, and startup
	// reconciliation merges only existing profiles at/above the merge floor.
	speakerMatchThreshold    = 0.40
	speakerLearnThreshold    = 0.50
	speakerMergeThreshold    = 0.38
	speakerSampleRate        = 16000
	speakerMinIdentifySample = 9600 // 16000 * 0.6 seconds
	speakerMaxWeight         = 20
	speakerMaxStoredSamples  = 50
	speakerTimeLayout        = "2006-01-02T15:04:05.000Z"
)

// speakerNamePattern matches the JS name pattern while using Go's RE2 Unicode
// classes. The explicit whitespace code points mirror JavaScript's \s inside a
// character class, including vertical tab, full-width, non-breaking, and zero-width spaces.
var speakerNamePattern = regexp.MustCompile(`(?:我叫|我的名字(?:是|叫)|[你您]?(?:可以)?叫我|就叫我|以后叫我)[\x{000B}\s：:,，\x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]*([\p{Han}A-Za-z0-9_·]{1,12})`)

// SpeakerMatch is the recognition result returned to the transcription route.
type SpeakerMatch struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	Name       string  `json:"name,omitempty"`
	IsNew      bool    `json:"isNew"`
	Similarity float64 `json:"similarity"`
}

var _ json.Marshaler = SpeakerMatch{}

// MarshalJSON keeps SpeakerMatch encodable when Similarity is NaN or infinite.
// JSON has no non-finite numbers; JSON.stringify emits null for them, so do the same.
func (m SpeakerMatch) MarshalJSON() ([]byte, error) {
	type safeSpeakerMatch struct {
		ID         string `json:"id"`
		Label      string `json:"label"`
		Name       string `json:"name,omitempty"`
		IsNew      bool   `json:"isNew"`
		Similarity any    `json:"similarity"`
	}
	var similarity any = m.Similarity
	if math.IsNaN(m.Similarity) || math.IsInf(m.Similarity, 0) {
		similarity = nil
	}
	return json.Marshal(safeSpeakerMatch{
		ID:         m.ID,
		Label:      m.Label,
		Name:       m.Name,
		IsNew:      m.IsNew,
		Similarity: similarity,
	})
}

type speakerProfile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Embedding   []float64 `json:"embedding"`
	Samples     int       `json:"samples"`
	UpdatedAt   string    `json:"updatedAt"`
	// MergedFrom records aliases folded into this canonical profile. It is
	// persistent so startup can idempotently remap historical message IDs.
	MergedFrom []string `json:"mergedFrom,omitempty"`
}

type speakerProfilesFile struct {
	NextNumber int              `json:"nextNumber"`
	Profiles   []speakerProfile `json:"profiles"`
}

// SpeakerProfileInfo is the non-biometric view of one local voiceprint. It is
// safe to return to the model: embeddings, sample counts and storage paths are
// deliberately absent.
type SpeakerProfileInfo struct {
	ID          string `json:"speakerId"`
	Label       string `json:"label"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	UpdatedAt   string `json:"updatedAt"`
}

const maxSpeakerDescriptionRunes = 300

// editableSpeakerNamePattern excludes brackets, quotes and line breaks so a
// model-provided name stays a single harmless display token in voice labels.
var editableSpeakerNamePattern = regexp.MustCompile(`^[\p{L}\p{N}_·.-]{1,24}$`)

// SpeakerProfiles clusters local speakers into stable user-1, user-2, ... IDs.
type SpeakerProfiles struct {
	modelPath      string
	storePath      string
	matchThreshold float64
	learnThreshold float64
	mergeThreshold float64

	mu        sync.Mutex
	extractor *sherpa_onnx.SpeakerEmbeddingExtractor
	data      speakerProfilesFile
	now       func() time.Time
}

// SpeakerThresholds configures one character's voiceprint matcher. Zero values
// fall back to the calibrated local defaults.
type SpeakerThresholds struct{ Match, Learn, Merge float64 }

var _ domain.SpeakerDirectory = (*SpeakerProfiles)(nil)

// NewSpeakerProfiles loads profiles.json if present. Missing, unreadable, or
// malformed files start a fresh local collection.
func NewSpeakerProfiles(voiceRoot string) *SpeakerProfiles {
	return NewSpeakerProfilesAt(filepath.Join(voiceRoot, "speaker", speakerModelFile), filepath.Join(voiceRoot, "speaker", "profiles.json"), SpeakerThresholds{})
}

// NewSpeakerProfilesAt loads a profiles file from a character-specific location
// while sharing the read-only CAM++ model from the host voice cache.
func NewSpeakerProfilesAt(modelPath, storePath string, thresholds SpeakerThresholds) *SpeakerProfiles {
	if thresholds.Match <= 0 {
		thresholds.Match = speakerMatchThreshold
	}
	if thresholds.Learn <= 0 {
		thresholds.Learn = speakerLearnThreshold
	}
	if thresholds.Merge <= 0 {
		thresholds.Merge = speakerMergeThreshold
	}
	service := &SpeakerProfiles{
		modelPath:      modelPath,
		storePath:      storePath,
		matchThreshold: thresholds.Match, learnThreshold: thresholds.Learn, mergeThreshold: thresholds.Merge,
		now: time.Now,
	}
	service.data = loadSpeakerProfiles(service.storePath)
	service.reconcileProfilesLocked()
	return service
}

func loadSpeakerProfiles(path string) speakerProfilesFile {
	fresh := speakerProfilesFile{NextNumber: 1, Profiles: []speakerProfile{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fresh
	}
	var parsed speakerProfilesFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fresh
	}
	if parsed.Profiles == nil {
		return fresh
	}
	if parsed.NextNumber < 1 {
		parsed.NextNumber = 1
	}
	return parsed
}

// saveLocked requires s.mu. It atomically replaces profiles.json with compact JSON.
func (s *SpeakerProfiles) saveLocked() error {
	encoded, err := json.Marshal(&s.data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.storePath), 0o700); err != nil {
		return err
	}
	return writeAtomicFile(s.storePath, s.storePath+".tmp", encoded)
}

func (s *SpeakerProfiles) updatedAtNow() string {
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	return now().UTC().Format(speakerTimeLayout)
}

// mergeSpeakerProfiles folds later profiles into an earlier canonical profile
// when their cosine similarity reaches speakerMergeThreshold. The surviving
// centroid is weighted by sample counts, names/descriptions are preserved, and
// every merged alias is recorded for an idempotent database remap.
func mergeSpeakerProfiles(profiles []speakerProfile) ([]speakerProfile, bool) {
	return mergeSpeakerProfilesAt(profiles, speakerMergeThreshold)
}

func mergeSpeakerProfilesAt(profiles []speakerProfile, threshold float64) ([]speakerProfile, bool) {
	merged := make([]speakerProfile, 0, len(profiles))
	changed := false
	for _, original := range profiles {
		candidate := original
		candidate.Embedding = append([]float64(nil), original.Embedding...)
		candidate.MergedFrom = append([]string(nil), original.MergedFrom...)
		didMerge := false
		for index := range merged {
			target := &merged[index]
			if len(target.Embedding) == 0 || len(target.Embedding) != len(candidate.Embedding) {
				continue
			}
			if cosineSimilarity(target.Embedding, candidate.Embedding) < threshold {
				continue
			}
			targetWeight := target.Samples
			if targetWeight < 1 {
				targetWeight = 1
			}
			if targetWeight > speakerMaxWeight {
				targetWeight = speakerMaxWeight
			}
			candidateWeight := candidate.Samples
			if candidateWeight < 1 {
				candidateWeight = 1
			}
			if candidateWeight > speakerMaxWeight {
				candidateWeight = speakerMaxWeight
			}
			weighted := make([]float64, len(target.Embedding))
			for feature := range weighted {
				weighted[feature] = (target.Embedding[feature]*float64(targetWeight) + candidate.Embedding[feature]*float64(candidateWeight)) / float64(targetWeight+candidateWeight)
			}
			target.Embedding = normalizeVector(weighted)
			target.Samples += candidate.Samples
			if target.Samples > speakerMaxStoredSamples {
				target.Samples = speakerMaxStoredSamples
			}
			if target.Name == "" {
				target.Name = candidate.Name
			}
			if target.Description == "" {
				target.Description = candidate.Description
			}
			if candidate.UpdatedAt > target.UpdatedAt {
				target.UpdatedAt = candidate.UpdatedAt
			}
			target.MergedFrom = append(target.MergedFrom, candidate.ID)
			target.MergedFrom = append(target.MergedFrom, candidate.MergedFrom...)
			didMerge = true
			changed = true
			break
		}
		if !didMerge {
			merged = append(merged, candidate)
		}
	}
	return merged, changed
}

// reconcileProfilesLocked merges similar existing profiles at startup. A
// verified byte-for-byte backup of profiles.json is written atomically before
// the merged collection replaces it; a failed backup or save leaves the
// original collection untouched.
func (s *SpeakerProfiles) reconcileProfilesLocked() {
	if len(s.data.Profiles) < 2 {
		return
	}
	merged, changed := mergeSpeakerProfilesAt(s.data.Profiles, s.mergeThreshold)
	if !changed {
		return
	}
	originalBytes, err := os.ReadFile(s.storePath)
	if err != nil {
		return
	}
	timestamp := time.Now().UTC().Format("20060102T150405.000Z")
	backupPath := filepath.Join(filepath.Dir(s.storePath), "profiles-before-merge-"+timestamp+".json")
	if err := writeAtomicFile(backupPath, backupPath+".tmp", originalBytes); err != nil {
		return
	}
	original := s.data.Profiles
	s.data.Profiles = merged
	if err := s.saveLocked(); err != nil {
		s.data.Profiles = original
	}
}

// MergeAliases returns old profile IDs mapped to their canonical survivor. The
// mapping is persisted in profiles.json and may be applied on every startup;
// SQL updates are idempotent.
// OwnerID 返回主人自己的声纹编号。
//
// 这里是单人自用的产品形态：主人几乎每句话都在，样本量远超偶尔出现的家人或访客，
// 所以取样本最多的那份档案。样本一样多时取编号最小的，保证结果稳定。
// 还没有任何档案时返回空字符串，调用方应把「认不出」当成主人处理。
func (s *SpeakerProfiles) OwnerID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := ""
	bestSamples := -1
	for _, profile := range s.data.Profiles {
		if profile.Samples > bestSamples || (profile.Samples == bestSamples && (owner == "" || profile.ID < owner)) {
			owner = profile.ID
			bestSamples = profile.Samples
		}
	}
	return owner
}

func (s *SpeakerProfiles) MergeAliases() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	aliases := make(map[string]string)
	for _, profile := range s.data.Profiles {
		for _, previous := range profile.MergedFrom {
			if previous != "" && previous != profile.ID {
				aliases[previous] = profile.ID
			}
		}
	}
	return aliases
}

// getExtractorLocked lazily creates the native extractor and requires s.mu.
func (s *SpeakerProfiles) getExtractorLocked() *sherpa_onnx.SpeakerEmbeddingExtractor {
	if s.extractor != nil {
		return s.extractor
	}
	if !fileExists(s.modelPath) {
		return nil
	}
	extractor := sherpa_onnx.NewSpeakerEmbeddingExtractor(&sherpa_onnx.SpeakerEmbeddingExtractorConfig{
		Model:      s.modelPath,
		NumThreads: 1,
		Debug:      0,
		Provider:   "cpu",
	})
	if extractor == nil {
		return nil
	}
	s.extractor = extractor
	return extractor
}

// Identify labels at least 0.6 seconds of 16 kHz mono audio. It returns nil when
// the model is unavailable, the embedding cannot be computed, or persistence of
// a brand-new profile fails (the in-memory data is rolled back in that case).
func (s *SpeakerProfiles) Identify(samples []float32) *SpeakerMatch {
	if len(samples) < speakerMinIdentifySample {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	extractor := s.getExtractorLocked()
	if extractor == nil {
		return nil
	}
	stream := extractor.CreateStream()
	if stream == nil {
		return nil
	}
	defer sherpa_onnx.DeleteOnlineStream(stream)
	stream.AcceptWaveform(speakerSampleRate, samples)
	stream.InputFinished()
	if !extractor.IsReady(stream) {
		return nil
	}
	raw := extractor.Compute(stream)
	if len(raw) == 0 {
		return nil
	}
	embedding := normalizeVector(raw)

	bestIndex := -1
	bestScore := math.Inf(-1)
	for index := range s.data.Profiles {
		profile := &s.data.Profiles[index]
		if len(profile.Embedding) != len(embedding) {
			continue
		}
		score := cosineSimilarity(profile.Embedding, embedding)
		if score > bestScore {
			bestScore = score
			bestIndex = index
		}
	}
	if bestIndex >= 0 && bestScore >= s.matchThreshold {
		profile := &s.data.Profiles[bestIndex]
		if bestScore >= s.learnThreshold {
			weight := profile.Samples
			if weight > speakerMaxWeight {
				weight = speakerMaxWeight
			}
			weighted := make([]float64, len(embedding))
			for index := range embedding {
				old := 0.0
				if index < len(profile.Embedding) {
					old = profile.Embedding[index]
				}
				weighted[index] = (old*float64(weight) + embedding[index]) / float64(weight+1)
			}
			nextEmbedding := normalizeVector(weighted)
			nextSamples := profile.Samples + 1
			if nextSamples > speakerMaxStoredSamples {
				nextSamples = speakerMaxStoredSamples
			}
			oldEmbedding := profile.Embedding
			oldSamples := profile.Samples
			oldUpdatedAt := profile.UpdatedAt
			profile.Embedding = nextEmbedding
			profile.Samples = nextSamples
			profile.UpdatedAt = s.updatedAtNow()
			if err := s.saveLocked(); err != nil {
				profile.Embedding = oldEmbedding
				profile.Samples = oldSamples
				profile.UpdatedAt = oldUpdatedAt
			}
		}
		return &SpeakerMatch{
			ID:         profile.ID,
			Label:      domain.SpeakerLabel(profile.ID),
			Name:       profile.Name,
			IsNew:      false,
			Similarity: bestScore,
		}
	}

	number := s.data.NextNumber
	id := "user-" + strconv.Itoa(number)
	profile := speakerProfile{
		ID:        id,
		Embedding: embedding,
		Samples:   1,
		UpdatedAt: s.updatedAtNow(),
	}
	oldProfiles := s.data.Profiles
	oldNextNumber := s.data.NextNumber
	s.data.Profiles = append(s.data.Profiles, profile)
	s.data.NextNumber = number + 1
	if err := s.saveLocked(); err != nil {
		s.data.Profiles = oldProfiles
		s.data.NextNumber = oldNextNumber
		return nil
	}
	return &SpeakerMatch{
		ID:         id,
		Label:      domain.SpeakerLabel(id),
		IsNew:      true,
		Similarity: bestScore,
	}
}

// LearnName stores a name only on the exact anonymous voiceprint named by speakerID.
func (s *SpeakerProfiles) LearnName(speakerID, text string) {
	name := extractSpeakerName(text)
	if name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.data.Profiles {
		profile := &s.data.Profiles[index]
		if profile.ID != speakerID {
			continue
		}
		if profile.Name == name {
			return
		}
		oldName := profile.Name
		oldUpdatedAt := profile.UpdatedAt
		profile.Name = name
		profile.UpdatedAt = s.updatedAtNow()
		if err := s.saveLocked(); err != nil {
			profile.Name = oldName
			profile.UpdatedAt = oldUpdatedAt
		}
		return
	}
}

// DisplayName returns the learned name, or an empty string when none is known.
func (s *SpeakerProfiles) DisplayName(speakerID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.data.Profiles {
		if s.data.Profiles[index].ID == speakerID {
			return s.data.Profiles[index].Name
		}
	}
	return ""
}

// ProfileDetails returns only the human-facing, non-biometric fields of an
// exact speaker ID. It lets chat remind the model of the current speaker's
// existing impression before the update tool revises it.
func (s *SpeakerProfiles) ProfileDetails(speakerID string) (domain.SpeakerProfileDetails, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.data.Profiles {
		profile := &s.data.Profiles[index]
		if profile.ID == speakerID {
			return domain.SpeakerProfileDetails{Name: profile.Name, Description: profile.Description, UpdatedAt: profile.UpdatedAt}, true
		}
	}
	return domain.SpeakerProfileDetails{}, false
}

func normalizedSpeakerReference(reference string) string {
	ref := strings.TrimSpace(reference)
	ref = strings.Trim(ref, "[]【】 ")
	if index := strings.IndexAny(ref, "（("); index > 0 {
		ref = strings.TrimSpace(ref[:index])
	}
	return ref
}

func (s *SpeakerProfiles) resolveSpeakerLocked(reference string) int {
	ref := normalizedSpeakerReference(reference)
	if ref == "" {
		return -1
	}
	lowerRef := strings.ToLower(ref)
	for index := range s.data.Profiles {
		id := s.data.Profiles[index].ID
		if strings.ToLower(id) == lowerRef || domain.SpeakerLabel(id) == ref {
			return index
		}
	}
	return -1
}

func normalizeEditableSpeakerName(raw string) (string, error) {
	name := trimJS(raw)
	if name == "" {
		return "", fmt.Errorf("声纹名字不能为空")
	}
	if !editableSpeakerNamePattern.MatchString(name) {
		return "", fmt.Errorf("声纹名字需为 1–24 个文字、字母、数字、下划线、点、连字符或中间点，不能包含空格、引号或括号")
	}
	return name, nil
}

func normalizeSpeakerDescription(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var out strings.Builder
	spacePending := false
	for _, r := range raw {
		if unicode.IsSpace(r) {
			spacePending = out.Len() > 0
			continue
		}
		if unicode.IsControl(r) {
			return "", fmt.Errorf("声纹简介不能包含控制字符")
		}
		if spacePending {
			out.WriteByte(' ')
			spacePending = false
		}
		out.WriteRune(r)
	}
	description := out.String()
	if utf8.RuneCountInString(description) > maxSpeakerDescriptionRunes {
		return "", fmt.Errorf("声纹简介最多 %d 个字符", maxSpeakerDescriptionRunes)
	}
	return description, nil
}

func speakerProfileInfo(profile speakerProfile) SpeakerProfileInfo {
	return SpeakerProfileInfo{ID: profile.ID, Label: domain.SpeakerLabel(profile.ID), Name: profile.Name, Description: profile.Description, UpdatedAt: profile.UpdatedAt}
}

// UpdateSpeakerProfile edits only the human-facing name and description of an
// existing profile. The biometric embedding, sample count, identifiers and
// aliases are never accepted from the caller. A name may only be assigned to
// an anonymous profile; an existing different name cannot be overwritten.
// Description is intentionally repeatable: each non-nil value replaces the
// previous impression as a whole, while nil leaves it untouched.
func (s *SpeakerProfiles) UpdateSpeakerProfile(reference string, name, description *string) (SpeakerProfileInfo, error) {
	if name == nil && description == nil {
		return SpeakerProfileInfo{}, fmt.Errorf("至少需要提供名字或简介")
	}
	var cleanName *string
	if name != nil {
		value, err := normalizeEditableSpeakerName(*name)
		if err != nil {
			return SpeakerProfileInfo{}, err
		}
		cleanName = &value
	}
	var cleanDescription *string
	if description != nil {
		value, err := normalizeSpeakerDescription(*description)
		if err != nil {
			return SpeakerProfileInfo{}, err
		}
		cleanDescription = &value
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.resolveSpeakerLocked(reference)
	if index < 0 {
		return SpeakerProfileInfo{}, fmt.Errorf("当前人物没有找到这个声纹说话人")
	}
	profile := &s.data.Profiles[index]
	if cleanName != nil && profile.Name != "" && profile.Name != *cleanName {
		return SpeakerProfileInfo{}, fmt.Errorf("这个声纹已经记录了名字「%s」，工具不能覆盖已有姓名", profile.Name)
	}
	oldName, oldDescription, oldUpdatedAt := profile.Name, profile.Description, profile.UpdatedAt
	changed := false
	if cleanName != nil && profile.Name != *cleanName {
		profile.Name = *cleanName
		changed = true
	}
	if cleanDescription != nil && profile.Description != *cleanDescription {
		profile.Description = *cleanDescription
		changed = true
	}
	if !changed {
		return speakerProfileInfo(*profile), nil
	}
	profile.UpdatedAt = s.updatedAtNow()
	if err := s.saveLocked(); err != nil {
		profile.Name = oldName
		profile.Description = oldDescription
		profile.UpdatedAt = oldUpdatedAt
		return SpeakerProfileInfo{}, fmt.Errorf("保存声纹档案失败: %w", err)
	}
	return speakerProfileInfo(*profile), nil
}

func extractSpeakerName(text string) string {
	match := speakerNamePattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return trimJS(match[1])
}

// normalizeVector reproduces normalized() from speakerProfiles.ts using float64
// arithmetic; a zero or NaN norm falls back to 1 just like `Math.sqrt(sum) || 1`.
func normalizeVector[T ~float32 | ~float64](values []T) []float64 {
	result := make([]float64, len(values))
	sum := 0.0
	for index, value := range values {
		number := float64(value)
		result[index] = number
		sum += number * number
	}
	norm := math.Sqrt(sum)
	if norm == 0 || math.IsNaN(norm) {
		norm = 1
	}
	for index := range result {
		result[index] /= norm
	}
	return result
}

func cosineSimilarity(a, b []float64) float64 {
	length := len(a)
	if len(b) < length {
		length = len(b)
	}
	sum := 0.0
	for index := 0; index < length; index++ {
		sum += a[index] * b[index]
	}
	return sum
}
