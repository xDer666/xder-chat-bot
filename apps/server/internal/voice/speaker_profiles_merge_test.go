package voice

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestMergeSpeakerProfilesWeightsAndAliases(t *testing.T) {
	second := normalizeVector([]float64{0.45, math.Sqrt(1 - 0.45*0.45)})
	profiles := []speakerProfile{
		{ID: "user-1", Embedding: normalizeVector([]float64{1, 0}), Samples: 11, UpdatedAt: "2026-01-01T00:00:00.000Z"},
		{ID: "user-2", Name: "小明", Embedding: second, Samples: 2, UpdatedAt: "2026-01-02T00:00:00.000Z"},
		{ID: "user-3", Embedding: normalizeVector([]float64{-1, 0}), Samples: 1, UpdatedAt: "2026-01-03T00:00:00.000Z"},
	}
	merged, changed := mergeSpeakerProfiles(profiles)
	if !changed || len(merged) != 2 {
		t.Fatalf("merged = %+v, changed=%v; want user-1+user-2 merged and user-3 kept", merged, changed)
	}
	if merged[0].ID != "user-1" || merged[0].Samples != 13 || merged[0].Name != "小明" {
		t.Fatalf("canonical profile = %+v, want user-1 samples=13 name=小明", merged[0])
	}
	if len(merged[0].MergedFrom) != 1 || merged[0].MergedFrom[0] != "user-2" {
		t.Fatalf("mergedFrom = %v, want [user-2]", merged[0].MergedFrom)
	}
	if merged[1].ID != "user-3" || len(merged[1].MergedFrom) != 0 {
		t.Fatalf("dissimilar profile changed: %+v", merged[1])
	}
	if merged[0].UpdatedAt != "2026-01-02T00:00:00.000Z" {
		t.Fatalf("updatedAt = %q, want latest merged timestamp", merged[0].UpdatedAt)
	}
}

func TestReconcileSpeakerProfilesBacksUpAndPersistsAliases(t *testing.T) {
	root := t.TempDir()
	second := normalizeVector([]float64{0.45, math.Sqrt(1 - 0.45*0.45)})
	raw, err := json.Marshal(speakerProfilesFile{
		NextNumber: 3,
		Profiles: []speakerProfile{
			{ID: "user-1", Embedding: normalizeVector([]float64{1, 0}), Samples: 3, UpdatedAt: "2026-01-01T00:00:00.000Z"},
			{ID: "user-2", Embedding: second, Samples: 1, UpdatedAt: "2026-01-02T00:00:00.000Z"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := writeSpeakerProfilesFixture(t, root, string(raw))
	service := NewSpeakerProfiles(root)
	if len(service.data.Profiles) != 1 || service.data.Profiles[0].ID != "user-1" {
		t.Fatalf("merged profiles = %+v", service.data.Profiles)
	}
	aliases := service.MergeAliases()
	if len(aliases) != 1 || aliases["user-2"] != "user-1" {
		t.Fatalf("aliases = %v, want user-2 -> user-1", aliases)
	}
	backups, err := filepath.Glob(filepath.Join(filepath.Dir(path), "profiles-before-merge-*.json"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, err=%v; want one backup", backups, err)
	}
	original, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	var before speakerProfilesFile
	if err := json.Unmarshal(original, &before); err != nil || len(before.Profiles) != 2 {
		t.Fatalf("backup = %+v, err=%v; want original two profiles", before, err)
	}
	reloaded := NewSpeakerProfiles(root)
	if got := reloaded.MergeAliases(); len(got) != 1 || got["user-2"] != "user-1" {
		t.Fatalf("persisted aliases = %v", got)
	}
	reloadedBackups, err := filepath.Glob(filepath.Join(filepath.Dir(path), "profiles-before-merge-*.json"))
	if err != nil || len(reloadedBackups) != 1 {
		t.Fatalf("restart created another backup or lost it: %v err=%v", reloadedBackups, err)
	}
}
