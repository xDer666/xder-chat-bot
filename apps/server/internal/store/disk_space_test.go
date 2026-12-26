package store

import (
	"strings"
	"testing"
)

func TestCheckBackupDiskSpace(t *testing.T) {
	cases := []struct {
		name          string
		available     uint64
		databaseBytes int64
		wantErr       bool
	}{
		{"exactly enough", 100, 100, false},
		{"ample space", 4096, 1024, false},
		{"insufficient space", 100, 101, true},
		{"zero available and required", 0, 0, false},
		{"zero available with requirement", 0, 1, true},
		{"negative requirement treated as zero", 0, -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBackupDiskSpace(tc.available, tc.databaseBytes)
			if tc.wantErr {
				if err == nil {
					t.Fatal("checkBackupDiskSpace() error = nil, want disk space error")
				}
				if !strings.Contains(err.Error(), "Insufficient disk space for a pre-migration backup") {
					t.Fatalf("error = %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("checkBackupDiskSpace() error = %v", err)
			}
		})
	}
}

func TestEnsureBackupDiskSpaceReadsFilesystem(t *testing.T) {
	if err := ensureBackupDiskSpace(t.TempDir(), 0); err != nil {
		t.Fatalf("ensureBackupDiskSpace() error = %v", err)
	}
}
