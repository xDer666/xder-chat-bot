package voice

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestUpdateSpeakerProfileRevisesExistingImpressionRepeatedly(t *testing.T) {
	root := t.TempDir()
	path := writeSpeakerProfilesFixture(t, root, `{"nextNumber":3,"profiles":[{"id":"user-1","name":"小明","description":"旧印象","embedding":[1,0],"samples":5,"updatedAt":"2026-01-01T00:00:00.000Z"},{"id":"user-2","name":"小红","description":"另一人","embedding":[0,1],"samples":2,"updatedAt":"2026-01-01T00:00:00.000Z"}]}`)
	service := NewSpeakerProfiles(root)
	service.now = func() time.Time { return time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC) }
	first := "老朋友，喜欢夜跑"
	info, err := service.UpdateSpeakerProfile("用户一（小明）", nil, &first)
	if err != nil { t.Fatalf("first impression update: %v", err) }
	if info.Name != "小明" || info.Description != first || info.UpdatedAt != "2026-12-25T05:00:00.000Z" { t.Fatalf("unexpected first update: %+v", info) }
	second := "老朋友，喜欢夜跑，最近开始学吉他"
	service.now = func() time.Time { return time.Date(2026, 12, 25, 6, 30, 0, 0, time.UTC) }
	info, err = service.UpdateSpeakerProfile("user-1", nil, &second)
	if err != nil { t.Fatalf("second impression update: %v", err) }
	if info.Name != "小明" || info.Description != second || info.UpdatedAt != "2026-12-25T06:30:00.000Z" { t.Fatalf("unexpected second update: %+v", info) }
	profile := service.data.Profiles[0]
	if !reflect.DeepEqual(profile.Embedding, []float64{1, 0}) || profile.Samples != 5 { t.Fatalf("biometric fields changed: %+v", profile) }
	if service.data.Profiles[1].Name != "小红" || service.data.Profiles[1].Description != "另一人" { t.Fatalf("other profile changed: %+v", service.data.Profiles[1]) }
	details, ok := service.ProfileDetails("user-1")
	if !ok || details.Name != "小明" || details.Description != second || details.UpdatedAt != "2026-12-25T06:30:00.000Z" { t.Fatalf("public details = %+v, ok=%v", details, ok) }
	reloaded := NewSpeakerProfiles(root)
	persisted, ok := reloaded.ProfileDetails("user-1")
	if !ok || persisted.Description != second { t.Fatalf("revised impression not persisted: %+v, ok=%v", persisted, ok) }
	if _, ok := reloaded.ProfileDetails("用户一（小明）"); ok { t.Fatal("profile metadata lookup must match the exact bound speaker ID") }
	raw, err := os.ReadFile(path)
	if err != nil || !json.Valid(raw) { t.Fatalf("persisted file invalid: err=%v body=%s", err, raw) }
}
