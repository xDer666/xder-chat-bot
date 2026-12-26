package voice

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUpdateSpeakerProfileOnlyEditsPublicFields(t *testing.T) {
	root := t.TempDir()
	path := writeSpeakerProfilesFixture(t, root, `{"nextNumber":3,"profiles":[{"id":"user-1","embedding":[1,0],"samples":2,"updatedAt":"2026-01-01T00:00:00.000Z"},{"id":"user-2","name":"旧名","description":"原简介","embedding":[0,1],"samples":5,"updatedAt":"2026-01-01T00:00:00.000Z"}]}`)
	service := NewSpeakerProfiles(root)
	service.now = func() time.Time { return time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC) }
	name, description := "小明", "  主人 的大学同学\n喜欢编程  "
	info, err := service.UpdateSpeakerProfile("user-1", &name, &description)
	if err != nil {
		t.Fatalf("UpdateSpeakerProfile: %v", err)
	}
	if info.ID != "user-1" || info.Label != "用户一" || info.Name != "小明" || info.Description != "主人 的大学同学 喜欢编程" {
		t.Fatalf("unexpected public info: %+v", info)
	}
	if info.UpdatedAt != "2026-12-25T05:00:00.000Z" {
		t.Fatalf("updatedAt = %q", info.UpdatedAt)
	}
	if service.data.NextNumber != 3 || len(service.data.Profiles) != 2 {
		t.Fatalf("collection shape changed: %+v", service.data)
	}
	if !reflect.DeepEqual(service.data.Profiles[0].Embedding, []float64{1, 0}) || service.data.Profiles[0].Samples != 2 {
		t.Fatalf("biometric fields changed: %+v", service.data.Profiles[0])
	}
	if service.data.Profiles[1].Name != "旧名" || service.data.Profiles[1].Description != "原简介" {
		t.Fatalf("other profile changed: %+v", service.data.Profiles[1])
	}
	reloaded := NewSpeakerProfiles(root)
	if reloaded.DisplayName("user-1") != "小明" {
		t.Fatalf("updated name not persisted: %q", reloaded.DisplayName("user-1"))
	}
	if reloaded.data.Profiles[0].Description != "主人 的大学同学 喜欢编程" {
		t.Fatalf("updated description not persisted: %q", reloaded.data.Profiles[0].Description)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !json.Valid(raw) {
		t.Fatalf("persisted file invalid: err=%v body=%s", err, raw)
	}
}

func TestUpdateSpeakerProfileRefusesToOverwriteNamedProfile(t *testing.T) {
	root := t.TempDir()
	writeSpeakerProfilesFixture(t, root, `{"nextNumber":2,"profiles":[{"id":"user-1","name":"小明","description":"旧简介","embedding":[1,0],"samples":1,"updatedAt":"2026-01-01T00:00:00.000Z"}]}`)
	service := NewSpeakerProfiles(root)
	name, description := "冒充者", "不应写入"
	if _, err := service.UpdateSpeakerProfile("用户一（小明）", &name, &description); err == nil {
		t.Fatal("overwriting an existing different name should fail")
	}
	profile := service.data.Profiles[0]
	if profile.Name != "小明" || profile.Description != "旧简介" || profile.UpdatedAt != "2026-01-01T00:00:00.000Z" {
		t.Fatalf("rejected update changed profile: %+v", profile)
	}
	same := "小明"
	empty := ""
	info, err := service.UpdateSpeakerProfile("用户一", &same, &empty)
	if err != nil || info.Name != "小明" || info.Description != "" {
		t.Fatalf("same-name description update failed: info=%+v err=%v", info, err)
	}
}

func TestUpdateSpeakerProfileValidationAndUnknownSpeaker(t *testing.T) {
	root := t.TempDir()
	writeSpeakerProfilesFixture(t, root, `{"nextNumber":2,"profiles":[{"id":"user-1","embedding":[1,0],"samples":1,"updatedAt":"2026-01-01T00:00:00.000Z"}]}`)
	service := NewSpeakerProfiles(root)
	for _, bad := range []string{"", "小 明", "[小明]", "a\\nb", strings.Repeat("长", 25)} {
		value := bad
		if _, err := service.UpdateSpeakerProfile("user-1", &value, nil); err == nil {
			t.Fatalf("invalid name %q should be rejected", bad)
		}
	}
	tooLong := strings.Repeat("长", maxSpeakerDescriptionRunes+1)
	if _, err := service.UpdateSpeakerProfile("user-1", nil, &tooLong); err == nil {
		t.Fatal("overlong description should be rejected")
	}
	if _, err := service.UpdateSpeakerProfile("user-1", nil, nil); err == nil {
		t.Fatal("empty update should be rejected")
	}
	name := "小明"
	if _, err := service.UpdateSpeakerProfile("user-9", &name, nil); err == nil {
		t.Fatal("unknown speaker should be rejected")
	}
	if service.data.Profiles[0].Name != "" || service.data.Profiles[0].Description != "" {
		t.Fatalf("invalid calls changed profile: %+v", service.data.Profiles[0])
	}
}
