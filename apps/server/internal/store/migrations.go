package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Migration SQL is embedded verbatim from the TypeScript implementation. The
// numbering is validated at runtime before any transaction is opened.
//
//go:embed migrations/*.sql
var embeddedMigrations embed.FS

var migrationFilenamePattern = regexp.MustCompile(`^([0-9]+)_[A-Za-z0-9_-]+\.sql$`)

type migration struct {
	file    string
	version int
	sql     string
}

type migrationFile struct {
	name string
	sql  string
}

func expectedMigrationError() error {
	return errors.New("Expected consecutive numbered SQLite migrations starting at 001")
}

func buildMigrations(files []migrationFile) ([]migration, error) {
	parsed := make([]migration, 0, len(files))
	for _, file := range files {
		match := migrationFilenamePattern.FindStringSubmatch(file.name)
		if match == nil {
			continue
		}
		version, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, expectedMigrationError()
		}
		parsed = append(parsed, migration{file: file.name, version: version, sql: file.sql})
	}
	sort.SliceStable(parsed, func(i, j int) bool { return parsed[i].version < parsed[j].version })
	if len(parsed) == 0 {
		return nil, expectedMigrationError()
	}
	for index := range parsed {
		if parsed[index].version != index+1 {
			return nil, expectedMigrationError()
		}
	}
	return parsed, nil
}

func loadEmbeddedMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(embeddedMigrations, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	files := make([]migrationFile, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !migrationFilenamePattern.MatchString(name) {
			continue
		}
		content, err := embeddedMigrations.ReadFile("migrations/" + name)
		if err != nil {
			return nil, fmt.Errorf("read embedded migration %s: %w", name, err)
		}
		files = append(files, migrationFile{name: name, sql: string(content)})
	}
	return buildMigrations(files)
}

// sqliteFileDSN builds a SQLite file URI. URL escaping keeps spaces, question
// marks, and other special characters in user data paths unambiguous.
func sqliteFileDSN(path string, params map[string]string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	dsn := url.URL{Scheme: "file", Path: slashed}
	if len(params) > 0 {
		query := url.Values{}
		for key, value := range params {
			query.Set(key, value)
		}
		dsn.RawQuery = query.Encode()
	}
	return dsn.String()
}

func sqlStringLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// migrate runs all pending migrations in one immediate transaction. If an
// existing database needs an upgrade, a consistent snapshot of the committed
// old version is created and verified before the first pending migration runs.
func migrate(ctx context.Context, db *sql.DB, dbPath, dataDir string, migrations []migration) (err error) {
	tx, beginErr := db.BeginTx(ctx, nil)
	if beginErr != nil {
		return fmt.Errorf("begin SQLite migration: %w", beginErr)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = migrateInTransaction(ctx, tx, dbPath, dataDir, migrations); err != nil {
		err = fmt.Errorf("SQLite migration failed; keep the database and check its version or restore a verified backup: %w", err)
		return err
	}
	if err = tx.Commit(); err != nil {
		_ = tx.Rollback()
		err = fmt.Errorf("SQLite migration failed; keep the database and check its version or restore a verified backup: %w", err)
		return err
	}
	return nil
}

func migrateInTransaction(ctx context.Context, tx *sql.Tx, dbPath, dataDir string, migrations []migration) error {
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY) STRICT"); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	applied := make([]int, 0, len(migrations))
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied = append(applied, version)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate schema_migrations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close schema_migrations rows: %w", err)
	}
	for index, version := range applied {
		if index >= len(migrations) || version != migrations[index].version {
			return errors.New("SQLite schema has an unknown or out-of-order migration version")
		}
	}
	pending := migrations[len(applied):]
	if len(applied) > 0 && len(pending) > 0 {
		if _, err := backupBeforeUpgrade(ctx, dbPath, dataDir); err != nil {
			return err
		}
	}
	for _, next := range pending {
		if _, err := tx.ExecContext(ctx, next.sql); err != nil {
			return fmt.Errorf("apply migration %s: %w", next.file, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", next.version); err != nil {
			return fmt.Errorf("record migration %s: %w", next.file, err)
		}
	}
	return nil
}

// sqliteDatabaseBytes returns the logical database size used by the TypeScript
// preflight check: PRAGMA page_count multiplied by PRAGMA page_size.
func sqliteDatabaseBytes(ctx context.Context, db *sql.DB) (int64, error) {
	var pages, pageSize int64
	if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		return 0, err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return 0, err
	}
	if pages < 0 || pageSize < 0 {
		return 0, errors.New("invalid SQLite page geometry")
	}
	if pages == 0 || pageSize == 0 {
		return 0, nil
	}
	const maxInt64 = int64(1<<63 - 1)
	if pages > maxInt64/pageSize {
		return 0, errors.New("SQLite database size exceeds supported range")
	}
	return pages * pageSize, nil
}

// backupBeforeUpgrade uses a separate read-only connection so it observes the
// old committed schema while the migration connection holds the write lock.
func backupBeforeUpgrade(ctx context.Context, dbPath, dataDir string) (snapshot string, err error) {
	id, err := newUUID()
	if err != nil {
		return "", err
	}
	snapshot = filepath.Join(dataDir, "chat-before-upgrade-"+id+".sqlite")
	source, err := sql.Open("sqlite", sqliteFileDSN(dbPath, map[string]string{"mode": "ro"}))
	if err != nil {
		return "", fmt.Errorf("open source database for backup: %w", err)
	}
	source.SetMaxOpenConns(1)
	defer source.Close()

	requiredBytes, err := sqliteDatabaseBytes(ctx, source)
	if err != nil {
		return "", fmt.Errorf("measure database for pre-migration backup: %w", err)
	}
	if err := ensureBackupDiskSpace(dataDir, requiredBytes); err != nil {
		return "", err
	}
	if _, err := source.ExecContext(ctx, "VACUUM INTO "+sqlStringLiteral(snapshot)); err != nil {
		_ = os.Remove(snapshot)
		return "", fmt.Errorf("create pre-migration backup: %w", err)
	}
	if err := verifyBackupQuickCheck(ctx, snapshot); err != nil {
		_ = os.Remove(snapshot)
		return "", err
	}
	return snapshot, nil
}

func verifyBackupQuickCheck(ctx context.Context, snapshot string) error {
	copyDB, err := sql.Open("sqlite", sqliteFileDSN(snapshot, map[string]string{"mode": "ro"}))
	if err != nil {
		return fmt.Errorf("open pre-migration backup: %w", err)
	}
	copyDB.SetMaxOpenConns(1)
	defer copyDB.Close()

	rows, err := copyDB.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return fmt.Errorf("run quick_check on pre-migration backup: %w", err)
	}
	results := 0
	allOK := true
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan quick_check result: %w", err)
		}
		results++
		if result != "ok" {
			allOK = false
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate quick_check result: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close quick_check rows: %w", err)
	}
	if results != 1 || !allOK {
		return errors.New("Pre-migration backup did not pass SQLite quick_check")
	}
	return nil
}
