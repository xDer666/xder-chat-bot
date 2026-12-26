package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func createDatabaseAtVersion(t *testing.T, dataDir string, version int) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	dbPath := filepath.Join(dataDir, "chat.sqlite")
	db, err := sql.Open("sqlite", sqliteFileDSN(dbPath, map[string]string{
		"_busy_timeout": "5000",
		"_foreign_keys": "on",
		"_journal_mode": "WAL",
		"_txlock":       "immediate",
	}))
	if err != nil {
		t.Fatalf("open raw database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
	if version < 0 || version > len(migrations) {
		t.Fatalf("invalid seed version %d", version)
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed transaction: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY) STRICT"); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for index := 0; index < version; index++ {
		if _, err := tx.ExecContext(ctx, migrations[index].sql); err != nil {
			t.Fatalf("seed migration %d: %v", migrations[index].version, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", migrations[index].version); err != nil {
			t.Fatalf("record seed migration %d: %v", migrations[index].version, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed transaction: %v", err)
	}
	return db
}

func queryIntColumn(t *testing.T, db *sql.DB, query string, args ...any) []int {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatalf("query integers: %v", err)
	}
	defer rows.Close()
	values := make([]int, 0)
	for rows.Next() {
		var value int
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("scan integer: %v", err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate integers: %v", err)
	}
	return values
}

func backupSnapshots(t *testing.T, dataDir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dataDir, "chat-before-upgrade-*.sqlite"))
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	return matches
}

func openReadOnly(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteFileDSN(path, map[string]string{"mode": "ro"}))
	if err != nil {
		t.Fatalf("open read-only database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestEmbeddedMigrationsAreConsecutive(t *testing.T) {
	migrations, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("loadEmbeddedMigrations() error = %v", err)
	}
	// 009_characters_plugins.sql and 010_voice_call_character.sql were added after
	// this test was written, and 011_model_settings_per_character.sql moved model
	// access onto the character card; the filename assertions below list them, so
	// the expected count follows the embedded migration set.
	if len(migrations) != 11 {
		t.Fatalf("embedded migration count = %d, want 11", len(migrations))
	}
	for index, item := range migrations {
		if item.version != index+1 {
			t.Fatalf("migration %d version = %d", index, item.version)
		}
		if strings.TrimSpace(item.sql) == "" {
			t.Fatalf("migration %s is empty", item.file)
		}
	}
	if migrations[0].file != "001_initial.sql" || migrations[6].file != "007_voice_call_records.sql" || migrations[7].file != "008_call_clip_speakers.sql" || migrations[8].file != "009_characters_plugins.sql" || migrations[9].file != "010_voice_call_character.sql" || migrations[10].file != "011_model_settings_per_character.sql" {
		t.Fatalf("unexpected migration filenames: %q .. %q", migrations[0].file, migrations[10].file)
	}
}

func TestBuildMigrationsValidation(t *testing.T) {
	cases := []struct {
		name      string
		files     []migrationFile
		wantErr   bool
		wantOrder []int
	}{
		{
			name:      "sorts by numeric version",
			files:     []migrationFile{{name: "2_second.sql", sql: "SELECT 2;"}, {name: "01_first.sql", sql: "SELECT 1;"}},
			wantOrder: []int{1, 2},
		},
		{
			name:    "empty",
			files:   nil,
			wantErr: true,
		},
		{
			name:    "must start at one",
			files:   []migrationFile{{name: "2_a.sql", sql: "SELECT 2;"}, {name: "3_b.sql", sql: "SELECT 3;"}},
			wantErr: true,
		},
		{
			name:    "gap",
			files:   []migrationFile{{name: "1_a.sql", sql: "SELECT 1;"}, {name: "3_b.sql", sql: "SELECT 3;"}},
			wantErr: true,
		},
		{
			name:    "duplicate",
			files:   []migrationFile{{name: "1_a.sql", sql: "SELECT 1;"}, {name: "01_b.sql", sql: "SELECT 1;"}},
			wantErr: true,
		},
		{
			name:    "overflowing version",
			files:   []migrationFile{{name: "999999999999999999999999999_a.sql", sql: "SELECT 1;"}},
			wantErr: true,
		},
		{
			name:      "ignores nonmatching names",
			files:     []migrationFile{{name: "README.md", sql: "ignored"}, {name: "1_a.sql", sql: "SELECT 1;"}},
			wantOrder: []int{1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildMigrations(tc.files)
			if tc.wantErr {
				if err == nil || err.Error() != "Expected consecutive numbered SQLite migrations starting at 001" {
					t.Fatalf("buildMigrations() error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("buildMigrations() error = %v", err)
			}
			if len(got) != len(tc.wantOrder) {
				t.Fatalf("len = %d, want %d", len(got), len(tc.wantOrder))
			}
			for index, item := range got {
				if item.version != tc.wantOrder[index] {
					t.Fatalf("order[%d] = %d, want %d", index, item.version, tc.wantOrder[index])
				}
			}
		})
	}
}

func TestOpenUpgradesExistingDatabaseWithVerifiedBackup(t *testing.T) {
	dataDir := t.TempDir()
	raw := createDatabaseAtVersion(t, dataDir, 3)
	ctx := context.Background()
	sessionID := "11111111-1111-4111-8111-111111111111"
	messageID := "22222222-2222-4222-8222-222222222222"
	createdAt := "2026-01-02T03:04:05.006Z"
	if _, err := raw.ExecContext(ctx,
		"INSERT INTO sessions (id, title, updated_at) VALUES (?, ?, ?)",
		sessionID, "Legacy chat", createdAt); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := raw.ExecContext(ctx,
		"INSERT INTO messages (id, session_id, role, content, status, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		messageID, sessionID, "assistant", "partial old", "streaming", createdAt); err != nil {
		t.Fatalf("seed streaming message: %v", err)
	}

	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open() upgrade error = %v", err)
	}
	defer st.Close()

	if got := queryIntColumn(t, st.db, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 11 || got[10] != 11 {
		t.Fatalf("upgraded versions = %v", got)
	}
	detail, err := st.GetSession(sessionID)
	if err != nil || detail == nil || len(detail.Messages) != 1 {
		t.Fatalf("GetSession() after upgrade = %+v, %v", detail, err)
	}
	if detail.Messages[0].Status != "failed" || detail.Messages[0].Content != "partial old" {
		t.Fatalf("startup recovery message = %+v", detail.Messages[0])
	}
	settings, err := st.GetSessionSettings(sessionID)
	if err != nil || settings.ContextWindowTokens != 100000 {
		t.Fatalf("upgraded session settings = %+v, %v", settings, err)
	}

	backups := backupSnapshots(t, dataDir)
	if len(backups) != 1 {
		t.Fatalf("backup count = %d, want 1: %v", len(backups), backups)
	}
	if !regexp.MustCompile(`^chat-before-upgrade-[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.sqlite$`).MatchString(filepath.Base(backups[0])) {
		t.Fatalf("backup filename = %q", filepath.Base(backups[0]))
	}
	backup := openReadOnly(t, backups[0])
	var quickCheck string
	if err := backup.QueryRow("PRAGMA quick_check").Scan(&quickCheck); err != nil || quickCheck != "ok" {
		t.Fatalf("backup quick_check = %q, %v", quickCheck, err)
	}
	if got := queryIntColumn(t, backup, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatalf("backup versions = %v, want 1..3", got)
	}
	if got := queryIntColumn(t, backup, "SELECT count(*) FROM sessions"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("backup session count = %v", got)
	}
	if got := queryIntColumn(t, backup, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_settings'"); len(got) != 1 || got[0] != 0 {
		t.Fatalf("backup unexpectedly contains pending schema: %v", got)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	reopened, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer reopened.Close()
	if got := backupSnapshots(t, dataDir); len(got) != 1 {
		t.Fatalf("reopen should not create another backup: %v", got)
	}
}

func TestMigrateRollsBackFailedPendingMigration(t *testing.T) {
	dataDir := t.TempDir()
	raw := createDatabaseAtVersion(t, dataDir, 1)
	ctx := context.Background()
	sessionID := "33333333-3333-4333-8333-333333333333"
	if _, err := raw.ExecContext(ctx,
		"INSERT INTO sessions (id, title, updated_at) VALUES (?, ?, ?)",
		sessionID, "Keep me", "2026-01-02T03:04:05.006Z"); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	migrations, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	broken := []migration{
		migrations[0],
		{file: "002_broken.sql", version: 2, sql: "CREATE TABLE rollback_probe (id INTEGER); INSERT INTO definitely_missing_table VALUES (1);"},
	}
	dbPath := filepath.Join(dataDir, "chat.sqlite")
	err = migrate(ctx, raw, dbPath, dataDir, broken)
	if err == nil || !strings.Contains(err.Error(), "SQLite migration failed; keep the database and check its version or restore a verified backup") {
		t.Fatalf("migrate() error = %v", err)
	}
	if got := queryIntColumn(t, raw, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("versions after rollback = %v, want [1]", got)
	}
	if got := queryIntColumn(t, raw, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'rollback_probe'"); len(got) != 1 || got[0] != 0 {
		t.Fatalf("partial DDL survived rollback: %v", got)
	}
	if got := queryIntColumn(t, raw, "SELECT count(*) FROM sessions WHERE id = ?", sessionID); len(got) != 1 || got[0] != 1 {
		t.Fatalf("existing session lost after rollback: %v", got)
	}
	backups := backupSnapshots(t, dataDir)
	if len(backups) != 1 {
		t.Fatalf("pending migration backup count = %d, want 1", len(backups))
	}
	backup := openReadOnly(t, backups[0])
	if got := queryIntColumn(t, backup, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("backup versions = %v, want [1]", got)
	}
}

func TestOpenRejectsUnknownMigrationVersion(t *testing.T) {
	dataDir := t.TempDir()
	raw := createDatabaseAtVersion(t, dataDir, 2)
	if _, err := raw.Exec("DELETE FROM schema_migrations WHERE version = 1"); err != nil {
		t.Fatalf("corrupt migration ledger: %v", err)
	}
	if _, err := Open(dataDir); err == nil || !strings.Contains(err.Error(), "unknown or out-of-order migration version") {
		t.Fatalf("Open() error = %v, want unknown migration version", err)
	}
	if backups := backupSnapshots(t, dataDir); len(backups) != 0 {
		t.Fatalf("invalid ledger should fail before backup: %v", backups)
	}
	if got := queryIntColumn(t, raw, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 1 || got[0] != 2 {
		t.Fatalf("migration ledger changed unexpectedly: %v", got)
	}
}
