// Package store implements durable conversation state on SQLite. Its exported
// API mirrors ConversationStore in src/database.ts.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"

	"xder-chat-bot/server/internal/domain"
)

const timestampLayout = "2006-01-02T15:04:05.000Z"

// Store owns the process-wide SQLite connection pool. database/sql makes the
// exported methods safe for concurrent callers; each connection receives the
// required PRAGMAs from the DSN.
type Store struct {
	db         *sql.DB
	callEvents *callEventStore
}

var (
	_ domain.ContextStore    = (*Store)(nil)
	_ domain.GenerationStore = (*Store)(nil)
)

// ErrSessionBusy is returned when a proactive assistant message would
// interleave with an active streaming generation in the same session.
var ErrSessionBusy = errors.New("session has an active generation")

// ErrSessionUserReplied is returned when the user added a message after the
// autonomous turn started, so the stale proactive message must be discarded.
var ErrSessionUserReplied = errors.New("user replied during proactive generation")

func nowUTC() string {
	return time.Now().UTC().Format(timestampLayout)
}

func newUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("generate UUID: %w", err)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16]), nil
}

// isJSWhitespace matches ECMAScript \s for the characters that can occur in
// message text. Go's unicode.IsSpace differs on U+0085 and U+FEFF, so spell out
// the ECMAScript set explicitly.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\ufeff', '\u2028', '\u2029':
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func trimJSWhitespace(value string) string {
	return strings.TrimFunc(value, isJSWhitespace)
}

// truncateSessionTitle mirrors:
// Array.from(content.replace(/\s+/g, " ")).slice(0, 60).join("")
func truncateSessionTitle(content string) string {
	collapsed := make([]rune, 0, len(content))
	inWhitespace := false
	for _, r := range content {
		if isJSWhitespace(r) {
			if !inWhitespace {
				collapsed = append(collapsed, ' ')
				inWhitespace = true
			}
			continue
		}
		inWhitespace = false
		collapsed = append(collapsed, r)
	}
	if len(collapsed) > 60 {
		collapsed = collapsed[:60]
	}
	return string(collapsed)
}

// Open creates the data directory if needed, configures SQLite for concurrent
// local access, applies pending migrations, and marks interrupted generations
// as failed.
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dbPath := filepath.Join(dataDir, "chat.sqlite")
	dsn := sqliteFileDSN(dbPath, map[string]string{
		"_busy_timeout": "5000",
		"_foreign_keys": "on",
		"_journal_mode": "WAL",
		"_txlock":       "immediate",
	})
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to SQLite database: %w", err)
	}
	var foreignKeys, busyTimeout int
	var journalMode string
	if err := db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify foreign_keys pragma: %w", err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify busy_timeout pragma: %w", err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify journal_mode pragma: %w", err)
	}
	if foreignKeys != 1 || busyTimeout != 5000 || !strings.EqualFold(journalMode, "wal") {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite pragmas are not configured as required (foreign_keys=%d, busy_timeout=%d, journal_mode=%s)", foreignKeys, busyTimeout, journalMode)
	}

	migrations, err := loadEmbeddedMigrations()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(ctx, db, dbPath, dataDir, migrations); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, "UPDATE messages SET status = 'failed' WHERE status = 'streaming'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("recover interrupted generations: %w", err)
	}
	return &Store{db: db, callEvents: newCallEventStore(dataDir)}, nil
}

// Close releases the SQLite connection pool.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

type rowScanner interface {
	Scan(dest ...any) error
}

// scanMessageFields scans the canonical message column order, optionally
// followed by extra destinations (used for the stable position column).
func scanMessageFields(scanner rowScanner, extra ...any) (domain.Message, error) {
	var message domain.Message
	var role, status string
	var audioID, speakerID, speakerName sql.NullString
	var audioDuration sql.NullInt64
	var imagesJSON []byte
	destinations := []any{
		&message.ID, &role, &message.Content, &status, &message.CreatedAt,
		&audioID, &audioDuration, &speakerID, &speakerName, &imagesJSON,
	}
	destinations = append(destinations, extra...)
	if err := scanner.Scan(destinations...); err != nil {
		return domain.Message{}, err
	}
	message.Role = role
	message.Status = domain.MessageStatus(status)
	if imagesJSON != nil {
		if err := json.Unmarshal(imagesJSON, &message.Images); err != nil {
			return domain.Message{}, errors.New("invalid stored message images")
		}
	}
	if audioID.Valid && audioID.String != "" && audioDuration.Valid {
		message.Audio = &domain.MessageAudio{
			ID:         audioID.String,
			DurationMs: int(audioDuration.Int64),
		}
	}
	if speakerID.Valid && speakerID.String != "" {
		message.SpeakerID = speakerID.String
	}
	if speakerName.Valid && speakerName.String != "" {
		message.SpeakerName = speakerName.String
	}
	return message, nil
}

const sessionColumns = "id, title, updated_at, COALESCE(character_id, '')"
const messageColumns = "id, role, content, status, created_at, audio_id, audio_duration_ms, speaker_id, speaker_name, images_json"

// ListSessions returns newest sessions first, breaking timestamp ties by most
// recently inserted row.
func (s *Store) ListSessions() ([]domain.Session, error) {
	return s.ListSessionsForCharacter(domain.DefaultCharacterID)
}

// ListSessionsForCharacter returns only conversations owned by one character.
func (s *Store) ListSessionsForCharacter(characterID string) ([]domain.Session, error) {
	rows, err := s.db.QueryContext(context.Background(),
		"SELECT "+sessionColumns+" FROM sessions WHERE character_id = ? ORDER BY updated_at DESC, rowid DESC", characterID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	sessions := make([]domain.Session, 0)
	for rows.Next() {
		var session domain.Session
		if err := rows.Scan(&session.ID, &session.Title, &session.UpdatedAt, &session.CharacterID); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sessions: %w", err)
	}
	return sessions, nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getSessionByID(ctx context.Context, queryer queryRower, id string) (*domain.Session, error) {
	var session domain.Session
	err := queryer.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM sessions WHERE id = ?", id).
		Scan(&session.ID, &session.Title, &session.UpdatedAt, &session.CharacterID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	return &session, nil
}

// GetSession returns a session with its ordered messages, or (nil, nil) when
// the session does not exist. Messages is always a non-nil slice.
func (s *Store) GetSession(id string) (*domain.SessionDetail, error) {
	ctx := context.Background()
	session, err := getSessionByID(ctx, s.db, id)
	if err != nil || session == nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+messageColumns+" FROM messages WHERE session_id = ? AND call_id IS NULL ORDER BY position", id)
	if err != nil {
		return nil, fmt.Errorf("list session messages: %w", err)
	}
	defer rows.Close()
	messages := make([]domain.Message, 0)
	for rows.Next() {
		message, scanErr := scanMessageFields(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan session message: %w", scanErr)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session messages: %w", err)
	}
	calls, err := s.listVoiceCalls(id)
	if err != nil {
		return nil, err
	}
	return &domain.SessionDetail{Session: *session, Messages: messages, Calls: calls}, nil
}

// GetSessionWithPositions returns the same ordered messages plus their SQLite
// insertion positions for context-window boundary accounting.
func (s *Store) GetSessionWithPositions(id string) (*domain.SessionWithPositions, error) {
	ctx := context.Background()
	session, err := getSessionByID(ctx, s.db, id)
	if err != nil || session == nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+messageColumns+", position FROM messages WHERE session_id = ? ORDER BY position", id)
	if err != nil {
		return nil, fmt.Errorf("list positioned session messages: %w", err)
	}
	defer rows.Close()
	messages := make([]domain.PositionedMessage, 0)
	for rows.Next() {
		var position int
		message, scanErr := scanMessageFields(rows, &position)
		if scanErr != nil {
			return nil, fmt.Errorf("scan positioned session message: %w", scanErr)
		}
		messages = append(messages, domain.PositionedMessage{Message: message, Position: position})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate positioned session messages: %w", err)
	}
	return &domain.SessionWithPositions{Session: *session, Messages: messages}, nil
}

// SessionExists reports whether a session with the given ID exists.
func (s *Store) SessionExists(id string) (bool, error) {
	var found int
	err := s.db.QueryRowContext(context.Background(), "SELECT 1 FROM sessions WHERE id = ?", id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check session existence: %w", err)
	}
	return true, nil
}

// GetSessionSettings returns the stored context window or the default when no
// row exists (including for an unknown session, matching the TypeScript API).
func (s *Store) GetSessionSettings(id string) (domain.SessionSettings, error) {
	var tokens int
	err := s.db.QueryRowContext(context.Background(),
		"SELECT context_window_tokens FROM session_settings WHERE session_id = ?", id).Scan(&tokens)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SessionSettings{ContextWindowTokens: domain.DefaultContextWindow}, nil
	}
	if err != nil {
		return domain.SessionSettings{}, fmt.Errorf("get session settings: %w", err)
	}
	return domain.SessionSettings{ContextWindowTokens: tokens}, nil
}

// SaveSessionSettings upserts per-session context settings.
func (s *Store) SaveSessionSettings(id string, settings domain.SessionSettings) (domain.SessionSettings, error) {
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO session_settings (session_id, context_window_tokens, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT (session_id) DO UPDATE SET
		   context_window_tokens = excluded.context_window_tokens,
		   updated_at = excluded.updated_at`,
		id, settings.ContextWindowTokens, nowUTC())
	if err != nil {
		return domain.SessionSettings{}, fmt.Errorf("save session settings: %w", err)
	}
	return settings, nil
}

// GetContextSummary returns the rolling summary for a session, if any.
func (s *Store) GetContextSummary(id string) (*domain.ContextSummary, error) {
	var summary domain.ContextSummary
	err := s.db.QueryRowContext(context.Background(),
		`SELECT summarized_through_position, summary, summary_tokens, source_model, prompt_version, updated_at
		   FROM session_context_summaries
		  WHERE session_id = ?`, id).
		Scan(&summary.SummarizedThrough, &summary.Summary, &summary.SummaryTokens,
			&summary.SourceModel, &summary.PromptVersion, &summary.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get context summary: %w", err)
	}
	return &summary, nil
}

// SaveContextSummary advances the summary only when the new boundary is
// strictly greater than the stored boundary.
func (s *Store) SaveContextSummary(id string, summary domain.ContextSummaryInput) (bool, error) {
	result, err := s.db.ExecContext(context.Background(),
		`INSERT INTO session_context_summaries
		   (session_id, summarized_through_position, summary, summary_tokens, source_model, prompt_version, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (session_id) DO UPDATE SET
		   summarized_through_position = excluded.summarized_through_position,
		   summary = excluded.summary,
		   summary_tokens = excluded.summary_tokens,
		   source_model = excluded.source_model,
		   prompt_version = excluded.prompt_version,
		   updated_at = excluded.updated_at
		 WHERE excluded.summarized_through_position > session_context_summaries.summarized_through_position`,
		id, summary.SummarizedThrough, summary.Summary, summary.SummaryTokens,
		summary.SourceModel, summary.PromptVersion, nowUTC())
	if err != nil {
		return false, fmt.Errorf("save context summary: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read context summary changes: %w", err)
	}
	return changed > 0, nil
}

// CreateSession inserts a new empty conversation with the TypeScript default title.
func (s *Store) CreateSession() (domain.Session, error) {
	return s.CreateSessionForCharacter(domain.DefaultCharacterID)
}

// CreateSessionForCharacter creates a conversation owned by characterID.
func (s *Store) CreateSessionForCharacter(characterID string) (domain.Session, error) {
	if characterID == "" {
		characterID = domain.DefaultCharacterID
	}
	id, err := newUUID()
	if err != nil {
		return domain.Session{}, err
	}
	session := domain.Session{ID: id, Title: "New chat", UpdatedAt: nowUTC(), CharacterID: characterID}
	if _, err := s.db.ExecContext(context.Background(),
		"INSERT INTO sessions (id, title, updated_at, character_id) VALUES (?, ?, ?, ?)",
		session.ID, session.Title, session.UpdatedAt, session.CharacterID); err != nil {
		return domain.Session{}, fmt.Errorf("create session: %w", err)
	}
	return session, nil
}

// GetModelSettings returns one character's persisted model settings, or
// (nil, nil) when that character has never saved any. Model access belongs to a
// character card, so the character is part of the lookup key.
func (s *Store) GetModelSettings(characterID string) (*domain.ModelSettingsRequest, error) {
	var mode string
	var baseURL, model, apiKey sql.NullString
	err := s.db.QueryRowContext(context.Background(),
		"SELECT mode, base_url, model, api_key FROM model_settings WHERE character_id = ?",
		characterID).
		Scan(&mode, &baseURL, &model, &apiKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get model settings: %w", err)
	}
	if mode == string(domain.ModelModeMock) {
		return &domain.ModelSettingsRequest{Mode: domain.ModelModeMock}, nil
	}
	if mode != string(domain.ModelModeOpenAI) || !baseURL.Valid || !model.Valid {
		return nil, errors.New("Stored model settings are invalid")
	}
	settings := &domain.ModelSettingsRequest{
		Mode:    domain.ModelModeOpenAI,
		BaseURL: baseURL.String,
		Model:   model.String,
	}
	if apiKey.Valid && apiKey.String != "" {
		key := apiKey.String
		settings.APIKey = &key
	}
	return settings, nil
}

// SaveModelSettings replaces one character's model settings row.
//
// A nil APIKey means "leave the stored key alone": switching model or endpoint
// must not require pasting the secret again. An empty or whitespace-only key
// clears it, and whitespace-only keys are persisted as SQL NULL so the schema
// constraint is preserved.
func (s *Store) SaveModelSettings(characterID string, settings domain.ModelSettingsRequest) error {
	openAI := settings.Mode == domain.ModelModeOpenAI
	var baseURLArg, modelArg any
	if openAI {
		baseURLArg = settings.BaseURL
		modelArg = settings.Model
	}
	if openAI && settings.APIKey == nil {
		_, err := s.db.ExecContext(context.Background(),
			`INSERT INTO model_settings (character_id, mode, base_url, model, api_key, updated_at)
			 VALUES (?, ?, ?, ?, NULL, ?)
			 ON CONFLICT (character_id) DO UPDATE SET
			   mode = excluded.mode,
			   base_url = excluded.base_url,
			   model = excluded.model,
			   updated_at = excluded.updated_at`,
			characterID, string(settings.Mode), baseURLArg, modelArg, nowUTC())
		if err != nil {
			return fmt.Errorf("save model settings: %w", err)
		}
		return nil
	}
	var apiKeyArg any
	if openAI && trimJSWhitespace(*settings.APIKey) != "" {
		apiKeyArg = *settings.APIKey
	}
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO model_settings (character_id, mode, base_url, model, api_key, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (character_id) DO UPDATE SET
		   mode = excluded.mode,
		   base_url = excluded.base_url,
		   model = excluded.model,
		   api_key = excluded.api_key,
		   updated_at = excluded.updated_at`,
		characterID, string(settings.Mode), baseURLArg, modelArg, apiKeyArg, nowUTC())
	if err != nil {
		return fmt.Errorf("save model settings: %w", err)
	}
	return nil
}

// HasMessage reports whether a message ID exists.
func (s *Store) HasMessage(id string) (bool, error) {
	var found int
	err := s.db.QueryRowContext(context.Background(), "SELECT 1 FROM messages WHERE id = ?", id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check message existence: %w", err)
	}
	return true, nil
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertMessage(ctx context.Context, execer sqlExecer, sessionID string, message domain.Message) error {
	var audioID, audioDuration, speakerID, speakerName, callID, imagesJSON any
	if len(message.Images) > 0 {
		encoded, err := json.Marshal(message.Images)
		if err != nil {
			return fmt.Errorf("encode message images: %w", err)
		}
		imagesJSON = string(encoded)
	}
	if message.Audio != nil {
		audioID = message.Audio.ID
		audioDuration = message.Audio.DurationMs
	}
	if message.SpeakerID != "" {
		speakerID = message.SpeakerID
	}
	if message.SpeakerName != "" {
		speakerName = message.SpeakerName
	}
	if message.CallID != "" {
		callID = message.CallID
	}
	_, err := execer.ExecContext(ctx,
		`INSERT INTO messages
		   (id, session_id, role, content, status, created_at, audio_id, audio_duration_ms, speaker_id, speaker_name, call_id, images_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		message.ID, sessionID, message.Role, message.Content, string(message.Status), message.CreatedAt,
		audioID, audioDuration, speakerID, speakerName, callID, imagesJSON)
	return err
}

// StartGeneration atomically retitles the session on its first message and
// inserts the user message plus the streaming assistant placeholder.
func (s *Store) StartGeneration(sessionID, generationID, content string, audio *domain.MessageAudio, speakerID, speakerName, callID string, images ...string) (domain.Message, domain.Message, error) {
	userID, err := newUUID()
	if err != nil {
		return domain.Message{}, domain.Message{}, err
	}
	createdAt := nowUTC()
	user := domain.Message{
		ID:        userID,
		Role:      "user",
		Content:   content,
		Images:    append([]string(nil), images...),
		Status:    domain.MessageStatusComplete,
		CreatedAt: createdAt,
	}
	if audio != nil {
		copied := *audio
		user.Audio = &copied
	}
	if speakerID != "" {
		user.SpeakerID = speakerID
	}
	if speakerName != "" {
		user.SpeakerName = speakerName
	}
	user.CallID = callID
	assistant := domain.Message{
		ID:        generationID,
		Role:      "assistant",
		Content:   "",
		Status:    domain.MessageStatusStreaming,
		CreatedAt: createdAt,
		CallID:    callID,
	}
	title := truncateSessionTitle(content)
	if len(images) > 0 && trimJSWhitespace(title) == "" {
		title = "[图片]"
	}

	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("begin start generation: %w", err)
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx,
		`UPDATE sessions
		    SET title = CASE WHEN EXISTS (SELECT 1 FROM messages WHERE session_id = ?) THEN title ELSE ? END,
		        updated_at = ?
		  WHERE id = ?`,
		sessionID, title, createdAt, sessionID)
	if err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("update session for generation: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("read session update count: %w", err)
	}
	if updated != 1 {
		return domain.Message{}, domain.Message{}, fmt.Errorf("session %q not found", sessionID)
	}
	if callID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE voice_calls SET session_id = ? WHERE id = ? AND session_id IS NULL", sessionID, callID); err != nil {
			return domain.Message{}, domain.Message{}, fmt.Errorf("attach voice call to session: %w", err)
		}
		var callMatches int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM voice_calls WHERE id = ? AND session_id = ?", callID, sessionID).Scan(&callMatches)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Message{}, domain.Message{}, fmt.Errorf("voice call %q does not belong to session %q", callID, sessionID)
		}
		if err != nil {
			return domain.Message{}, domain.Message{}, fmt.Errorf("check voice call for generation: %w", err)
		}
	}
	if err := insertMessage(ctx, tx, sessionID, user); err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("insert user message: %w", err)
	}
	if err := insertMessage(ctx, tx, sessionID, assistant); err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("insert assistant message: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, domain.Message{}, fmt.Errorf("commit start generation: %w", err)
	}
	return user, assistant, nil
}

func isTerminalMessageStatus(status domain.MessageStatus) bool {
	return status == domain.MessageStatusComplete ||
		status == domain.MessageStatusStopped ||
		status == domain.MessageStatusFailed
}

// FinishGeneration finalizes the still-streaming primary assistant message and
// appends any additional assistant segments in the same transaction. Any error
// rolls the whole operation back.
func (s *Store) FinishGeneration(sessionID string, messages []domain.Message) error {
	if len(messages) == 0 {
		return errors.New("Generation produced no messages")
	}
	primary := messages[0]
	if !isTerminalMessageStatus(primary.Status) {
		return errors.New("Generation status must be terminal")
	}

	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin finish generation: %w", err)
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx,
		`UPDATE messages SET content = ?, status = ?
		  WHERE id = ? AND session_id = ? AND status = 'streaming'`,
		primary.Content, string(primary.Status), primary.ID, sessionID)
	if err != nil {
		return fmt.Errorf("finalize assistant message: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read finalize change count: %w", err)
	}
	if changed != 1 {
		return errors.New("Generation no longer streaming")
	}
	for _, message := range messages[1:] {
		if message.Role != "assistant" {
			return errors.New("Only assistant messages can follow a reply")
		}
		if !isTerminalMessageStatus(message.Status) {
			return errors.New("Generation status must be terminal")
		}
		if err := insertMessage(ctx, tx, sessionID, message); err != nil {
			return fmt.Errorf("insert follow-up assistant message: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET updated_at = ? WHERE id = ?", nowUTC(), sessionID); err != nil {
		return fmt.Errorf("update session timestamp: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit finish generation: %w", err)
	}
	return nil
}

// AppendAssistantMessage persists one complete assistant-originated message
// without creating a synthetic user turn. It is used by the proactive plugin.
// The insert refuses to interleave with an active streaming generation. No
// table migration is required because messages already support standalone
// complete assistant rows.
func (s *Store) AppendAssistantMessage(sessionID, content, afterUserMessageID string) (domain.Message, error) {
	if strings.TrimSpace(content) == "" {
		return domain.Message{}, errors.New("assistant message content is empty")
	}
	id, err := newUUID()
	if err != nil {
		return domain.Message{}, err
	}
	createdAt := nowUTC()
	message := domain.Message{ID: id, Role: "assistant", Content: content, Status: domain.MessageStatusComplete, CreatedAt: createdAt}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, fmt.Errorf("begin append assistant message: %w", err)
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id = ?", sessionID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return domain.Message{}, fmt.Errorf("session %q not found", sessionID)
	} else if err != nil {
		return domain.Message{}, fmt.Errorf("check session for proactive message: %w", err)
	}
	expectedUserPosition := int64(-1)
	if afterUserMessageID != "" {
		queryErr := tx.QueryRowContext(ctx, `SELECT position FROM messages WHERE id = ? AND session_id = ? AND role = 'user'`, afterUserMessageID, sessionID).Scan(&expectedUserPosition)
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) {
			return domain.Message{}, fmt.Errorf("resolve proactive user anchor: %w", queryErr)
		}
	}
	result, err := tx.ExecContext(ctx,
		`INSERT INTO messages (id, session_id, role, content, status, created_at)
		 SELECT ?, ?, 'assistant', ?, 'complete', ?
		 WHERE NOT EXISTS (SELECT 1 FROM messages WHERE session_id = ? AND status = 'streaming')
		   AND NOT EXISTS (SELECT 1 FROM messages newer WHERE newer.session_id = ? AND newer.role = 'user' AND newer.position > ?)`,
		message.ID, sessionID, message.Content, createdAt, sessionID, sessionID, expectedUserPosition)
	if err != nil {
		return domain.Message{}, fmt.Errorf("insert proactive assistant message: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return domain.Message{}, fmt.Errorf("read proactive insert count: %w", err)
	}
	if inserted != 1 {
		var newerUser int
		newerErr := tx.QueryRowContext(ctx, `SELECT 1 FROM messages WHERE session_id = ? AND role = 'user' AND position > ? LIMIT 1`, sessionID, expectedUserPosition).Scan(&newerUser)
		if newerErr == nil {
			return domain.Message{}, ErrSessionUserReplied
		}
		if !errors.Is(newerErr, sql.ErrNoRows) {
			return domain.Message{}, fmt.Errorf("check reply race: %w", newerErr)
		}
		return domain.Message{}, ErrSessionBusy
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET updated_at = ? WHERE id = ?", createdAt, sessionID); err != nil {
		return domain.Message{}, fmt.Errorf("update session for proactive message: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, fmt.Errorf("commit proactive assistant message: %w", err)
	}
	return message, nil
}

// GetMessageRecord looks up the lightweight message fields used for audio
// replacement. Missing rows return (nil, nil).
func (s *Store) GetMessageRecord(id string) (*domain.MessageRecord, error) {
	var record domain.MessageRecord
	var audioID sql.NullString
	err := s.db.QueryRowContext(context.Background(), "SELECT id, role, audio_id FROM messages WHERE id = ?", id).
		Scan(&record.ID, &record.Role, &audioID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get message record: %w", err)
	}
	if audioID.Valid {
		record.AudioID = audioID.String
	}
	return &record, nil
}

// ReplaceMessageAudio atomically swaps a message's audio reference and returns
// the previous audio ID ("" when it had none).
func (s *Store) ReplaceMessageAudio(messageID string, audio domain.MessageAudio) (previousAudioID string, found bool, err error) {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("begin replace message audio: %w", err)
	}
	defer tx.Rollback()

	var previous sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT audio_id FROM messages WHERE id = ?", messageID).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get previous message audio: %w", err)
	}
	result, err := tx.ExecContext(ctx, "UPDATE messages SET audio_id = ?, audio_duration_ms = ? WHERE id = ?",
		audio.ID, audio.DurationMs, messageID)
	if err != nil {
		return "", false, fmt.Errorf("replace message audio: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return "", false, fmt.Errorf("read audio update count: %w", err)
	}
	if changed != 1 {
		return "", false, errors.New("Message audio update did not affect one row")
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("commit replace message audio: %w", err)
	}
	return previous.String, true, nil
}
