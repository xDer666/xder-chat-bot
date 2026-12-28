package store

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

var uuidV4Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func assertTimestamp(t *testing.T, value string) {
	t.Helper()
	parsed, err := time.Parse(timestampLayout, value)
	if err != nil {
		t.Fatalf("timestamp %q is not UTC RFC3339 with milliseconds: %v", value, err)
	}
	if parsed.UTC().Format(timestampLayout) != value {
		t.Fatalf("timestamp %q is not in canonical UTC millisecond form", value)
	}
}

func TestOpenInitializesEmptyDatabase(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer st.Close()

	var foreignKeys, busyTimeout int
	var journalMode string
	if err := st.db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, %v", foreignKeys, err)
	}
	if err := st.db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil || busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, %v", busyTimeout, err)
	}
	if err := st.db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil || !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, %v", journalMode, err)
	}
	if got := queryIntColumn(t, st.db, "SELECT version FROM schema_migrations ORDER BY version"); len(got) != 12 || got[0] != 1 || got[11] != 12 {
		t.Fatalf("schema versions = %v", got)
	}
	if backups := backupSnapshots(t, dataDir); len(backups) != 0 {
		t.Fatalf("first creation must not back up: %v", backups)
	}

	sessions, err := st.ListSessions()
	if err != nil || sessions == nil || len(sessions) != 0 {
		t.Fatalf("ListSessions() = %#v, %v; want non-nil empty", sessions, err)
	}
	if detail, err := st.GetSession("missing"); err != nil || detail != nil {
		t.Fatalf("GetSession(missing) = %+v, %v; want nil, nil", detail, err)
	}
	if detail, err := st.GetSessionWithPositions("missing"); err != nil || detail != nil {
		t.Fatalf("GetSessionWithPositions(missing) = %+v, %v; want nil, nil", detail, err)
	}
	if exists, err := st.SessionExists("missing"); err != nil || exists {
		t.Fatalf("SessionExists(missing) = %v, %v", exists, err)
	}
	if settings, err := st.GetSessionSettings("missing"); err != nil || settings.ContextWindowTokens != domain.DefaultContextWindow {
		t.Fatalf("GetSessionSettings(missing) = %+v, %v", settings, err)
	}
	if settings, err := st.GetModelSettings(domain.DefaultCharacterID); err != nil || settings != nil {
		t.Fatalf("GetModelSettings() initial = %+v, %v; want nil, nil", settings, err)
	}
	if exists, err := st.HasMessage("missing"); err != nil || exists {
		t.Fatalf("HasMessage(missing) = %v, %v", exists, err)
	}
}

func TestListSessionsOrderingAndEmptyMessageSlices(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	first, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	if !uuidV4Pattern.MatchString(first.ID) || first.Title != "New chat" {
		t.Fatalf("created session = %+v", first)
	}
	assertTimestamp(t, first.UpdatedAt)
	second, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("CreateSession produced duplicate IDs")
	}

	older := "2026-01-02T03:04:05.001Z"
	newer := "2026-01-02T03:04:05.002Z"
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", older, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", newer, second.ID); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSessions()
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("ListSessions() by timestamp = %+v, %v", list, err)
	}

	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ?", older); err != nil {
		t.Fatal(err)
	}
	list, err = st.ListSessions()
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("ListSessions() tie break = %+v, %v", list, err)
	}

	detail, err := st.GetSession(first.ID)
	if err != nil || detail == nil || detail.Messages == nil || len(detail.Messages) != 0 {
		t.Fatalf("GetSession() empty = %+v, %v", detail, err)
	}
	encoded, err := json.Marshal(detail)
	if err != nil || !strings.Contains(string(encoded), `"messages":[]`) {
		t.Fatalf("empty messages JSON = %s, %v", encoded, err)
	}
	positions, err := st.GetSessionWithPositions(first.ID)
	if err != nil || positions == nil || positions.Messages == nil || len(positions.Messages) != 0 {
		t.Fatalf("GetSessionWithPositions() empty = %+v, %v", positions, err)
	}
	if exists, err := st.SessionExists(first.ID); err != nil || !exists {
		t.Fatalf("SessionExists(existing) = %v, %v", exists, err)
	}
}

func TestSessionSettingsAndContextSummary(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.SaveSessionSettings(session.ID, domain.SessionSettings{ContextWindowTokens: 64000})
	if err != nil || got.ContextWindowTokens != 64000 {
		t.Fatalf("SaveSessionSettings() = %+v, %v", got, err)
	}
	loaded, err := st.GetSessionSettings(session.ID)
	if err != nil || loaded.ContextWindowTokens != 64000 {
		t.Fatalf("GetSessionSettings() = %+v, %v", loaded, err)
	}
	if got, err = st.SaveSessionSettings(session.ID, domain.SessionSettings{ContextWindowTokens: 128000}); err != nil || got.ContextWindowTokens != 128000 {
		t.Fatalf("SaveSessionSettings() update = %+v, %v", got, err)
	}
	if loaded, err = st.GetSessionSettings(session.ID); err != nil || loaded.ContextWindowTokens != 128000 {
		t.Fatalf("GetSessionSettings() after update = %+v, %v", loaded, err)
	}
	if _, err := st.SaveSessionSettings("missing-session", domain.SessionSettings{ContextWindowTokens: 64000}); err == nil {
		t.Fatal("SaveSessionSettings for missing session should fail foreign key")
	}

	first := domain.ContextSummaryInput{
		SummarizedThrough: 4, Summary: "first summary", SummaryTokens: 12,
		SourceModel: "mock", PromptVersion: "xder-context-summary-v1",
	}
	changed, err := st.SaveContextSummary(session.ID, first)
	if err != nil || !changed {
		t.Fatalf("SaveContextSummary(first) = %v, %v", changed, err)
	}
	summary, err := st.GetContextSummary(session.ID)
	if err != nil || summary == nil {
		t.Fatalf("GetContextSummary() = %+v, %v", summary, err)
	}
	assertTimestamp(t, summary.UpdatedAt)
	if summary.SummarizedThrough != 4 || summary.Summary != "first summary" || summary.SummaryTokens != 12 ||
		summary.SourceModel != "mock" || summary.PromptVersion != "xder-context-summary-v1" {
		t.Fatalf("stored summary = %+v", summary)
	}
	for _, boundary := range []int{4, 3, 0} {
		next := first
		next.SummarizedThrough = boundary
		next.Summary = "should not replace"
		changed, err = st.SaveContextSummary(session.ID, next)
		if err != nil || changed {
			t.Fatalf("SaveContextSummary(boundary %d) = %v, %v; want false, nil", boundary, changed, err)
		}
	}
	if summary, _ = st.GetContextSummary(session.ID); summary == nil || summary.Summary != "first summary" || summary.SummarizedThrough != 4 {
		t.Fatalf("summary changed by non-advancing writes: %+v", summary)
	}
	second := domain.ContextSummaryInput{
		SummarizedThrough: 9, Summary: "second summary", SummaryTokens: 20,
		SourceModel: "openai:gpt", PromptVersion: "xder-context-summary-v1",
	}
	changed, err = st.SaveContextSummary(session.ID, second)
	if err != nil || !changed {
		t.Fatalf("SaveContextSummary(advance) = %v, %v", changed, err)
	}
	if summary, _ = st.GetContextSummary(session.ID); summary == nil || summary.Summary != "second summary" || summary.SummarizedThrough != 9 || summary.SummaryTokens != 20 || summary.SourceModel != "openai:gpt" {
		t.Fatalf("advanced summary = %+v", summary)
	}
	if _, err := st.SaveContextSummary("missing-session", first); err == nil {
		t.Fatal("SaveContextSummary for missing session should fail foreign key")
	}
}

func TestModelSettingsPersistence(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	character := domain.DefaultCharacterID
	key := "sk-secret"
	if err := st.SaveModelSettings(character, domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v1", Model: "model-a", APIKey: &key,
	}); err != nil {
		t.Fatalf("SaveModelSettings(openai) = %v", err)
	}
	loaded, err := st.GetModelSettings(character)
	if err != nil || loaded == nil || loaded.Mode != domain.ModelModeOpenAI || loaded.BaseURL != "https://api.example.com/v1" ||
		loaded.Model != "model-a" || loaded.APIKey == nil || *loaded.APIKey != key {
		t.Fatalf("GetModelSettings(openai) = %+v, %v", loaded, err)
	}

	if err := st.SaveModelSettings(character, domain.ModelSettingsRequest{
		Mode: domain.ModelModeMock, BaseURL: "ignored", Model: "ignored", APIKey: &key,
	}); err != nil {
		t.Fatalf("SaveModelSettings(mock) = %v", err)
	}
	loaded, err = st.GetModelSettings(character)
	if err != nil || loaded == nil || loaded.Mode != domain.ModelModeMock || loaded.BaseURL != "" || loaded.Model != "" || loaded.APIKey != nil {
		t.Fatalf("GetModelSettings(mock) = %+v, %v", loaded, err)
	}

	blank := " \t "
	if err := st.SaveModelSettings(character, domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v2", Model: "model-b", APIKey: &blank,
	}); err != nil {
		t.Fatalf("SaveModelSettings(blank key) = %v", err)
	}
	loaded, err = st.GetModelSettings(character)
	if err != nil || loaded == nil || loaded.APIKey != nil || loaded.Model != "model-b" {
		t.Fatalf("GetModelSettings(blank key) = %+v, %v", loaded, err)
	}

	if err := st.SaveModelSettings(character, domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v1", Model: "",
	}); err == nil {
		t.Fatal("SaveModelSettings(openai without model) should fail CHECK constraint")
	}
	if err := st.SaveModelSettings(character, domain.ModelSettingsRequest{Mode: domain.ModelMode("bogus")}); err == nil {
		t.Fatal("SaveModelSettings(invalid mode) should fail CHECK constraint")
	}

	// 每张人物卡一份：第二个人物保存自己的配置后，默认人物那一行必须原样不动。
	second, err := st.CreateCharacter("第二个人物", "second-character")
	if err != nil {
		t.Fatalf("CreateCharacter() = %v", err)
	}
	if settings, err := st.GetModelSettings(second.ID); err != nil || settings != nil {
		t.Fatalf("GetModelSettings(new character) = %+v, %v; want nil, nil", settings, err)
	}
	if err := st.SaveModelSettings(second.ID, domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/second", Model: "model-second",
	}); err != nil {
		t.Fatalf("SaveModelSettings(second) = %v", err)
	}
	secondLoaded, err := st.GetModelSettings(second.ID)
	if err != nil || secondLoaded == nil || secondLoaded.Model != "model-second" || secondLoaded.BaseURL != "https://api.example.com/second" {
		t.Fatalf("GetModelSettings(second) = %+v, %v", secondLoaded, err)
	}
	defaultLoaded, err := st.GetModelSettings(character)
	if err != nil || defaultLoaded == nil || defaultLoaded.Model != "model-b" || defaultLoaded.BaseURL != "https://api.example.com/v2" {
		t.Fatalf("default character settings changed by the second character: %+v, %v", defaultLoaded, err)
	}
}

func TestTruncateSessionTitle(t *testing.T) {
	emoji61 := strings.Repeat("😀", 61)
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"collapses ECMAScript whitespace", "  Hello\t\u00a0world \n", " Hello world "},
		{"FEFF is whitespace but NEL is not", "a\ufeffb\u0085c", "a b\u0085c"},
		{"unicode space separator", "a\u2003b", "a b"},
		{"truncates by unicode code point", emoji61, strings.Repeat("😀", 60)},
		{"keeps short text and edges", "  spaced  ", " spaced "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncateSessionTitle(tc.content); got != tc.want {
				t.Fatalf("truncateSessionTitle(%q) = %q, want %q", tc.content, got, tc.want)
			}
		})
	}
}

func TestStartAndFinishGeneration(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	const oldTime = "2006-01-02T03:04:05.006Z"
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}

	generationID := "44444444-4444-4444-8444-444444444444"
	audio := &domain.MessageAudio{ID: "55555555-5555-4555-8555-555555555555", DurationMs: 4321}
	content := "  Hello\t\u00a0world \n"
	user, assistant, err := st.StartGeneration(session.ID, generationID, content, audio, "user-2", "小明", "")
	if err != nil {
		t.Fatalf("StartGeneration() error = %v", err)
	}
	if !uuidV4Pattern.MatchString(user.ID) {
		t.Fatalf("user ID = %q, want UUID v4", user.ID)
	}
	if user.Role != "user" || user.Content != content || user.Status != domain.MessageStatusComplete ||
		user.SpeakerID != "user-2" || user.SpeakerName != "小明" || user.Audio == nil ||
		user.Audio.ID != audio.ID || user.Audio.DurationMs != audio.DurationMs {
		t.Fatalf("user message = %+v", user)
	}
	if assistant.ID != generationID || assistant.Role != "assistant" || assistant.Content != "" ||
		assistant.Status != domain.MessageStatusStreaming || assistant.SpeakerID != "" || assistant.Audio != nil {
		t.Fatalf("assistant placeholder = %+v", assistant)
	}
	if user.CreatedAt != assistant.CreatedAt {
		t.Fatal("user and assistant placeholders must share createdAt")
	}
	assertTimestamp(t, user.CreatedAt)
	audio.ID = "mutated-after-call"
	if user.Audio.ID != "55555555-5555-4555-8555-555555555555" {
		t.Fatal("StartGeneration must copy the audio value")
	}

	detail, err := st.GetSession(session.ID)
	if err != nil || detail == nil || len(detail.Messages) != 2 {
		t.Fatalf("GetSession() after start = %+v, %v", detail, err)
	}
	if detail.Session.Title != " Hello world " {
		t.Fatalf("session title = %q, want collapsed first message", detail.Session.Title)
	}
	if detail.Session.UpdatedAt == oldTime {
		t.Fatal("StartGeneration did not update session timestamp")
	}
	assertTimestamp(t, detail.Session.UpdatedAt)
	if detail.Messages[0].ID != user.ID || detail.Messages[1].ID != generationID || detail.Messages[1].Status != domain.MessageStatusStreaming {
		t.Fatalf("stored messages = %+v", detail.Messages)
	}
	positioned, err := st.GetSessionWithPositions(session.ID)
	if err != nil || positioned == nil || len(positioned.Messages) != 2 || positioned.Messages[0].Position >= positioned.Messages[1].Position {
		t.Fatalf("GetSessionWithPositions() = %+v, %v", positioned, err)
	}

	// A second concurrent generation must fail and roll back its title/time update.
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.StartGeneration(session.ID, "66666666-6666-4666-8666-666666666666", "Conflicting", nil, "", "", ""); err == nil {
		t.Fatal("second streaming generation should violate one_active_generation_per_session")
	}
	detail, err = st.GetSession(session.ID)
	if err != nil || len(detail.Messages) != 2 || detail.Session.UpdatedAt != oldTime || detail.Session.Title != " Hello world " {
		t.Fatalf("failed second start left partial changes: %+v, %v", detail, err)
	}

	extra := domain.Message{
		ID: "77777777-7777-4777-8777-777777777777", Role: "assistant", Content: " 第二段",
		Status: domain.MessageStatusComplete, CreatedAt: "2026-01-02T03:04:06.000Z",
	}
	primary := assistant
	primary.Content = "第一段"
	primary.Status = domain.MessageStatusComplete
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishGeneration(session.ID, []domain.Message{primary, extra}); err != nil {
		t.Fatalf("FinishGeneration() error = %v", err)
	}
	detail, err = st.GetSession(session.ID)
	if err != nil || len(detail.Messages) != 3 {
		t.Fatalf("GetSession() after finish = %+v, %v", detail, err)
	}
	if detail.Messages[1].ID != generationID || detail.Messages[1].Content != "第一段" ||
		detail.Messages[1].Status != domain.MessageStatusComplete || detail.Messages[1].CreatedAt != assistant.CreatedAt {
		t.Fatalf("finalized primary = %+v", detail.Messages[1])
	}
	if detail.Messages[2].ID != extra.ID || detail.Messages[2].Role != "assistant" ||
		detail.Messages[2].Content != extra.Content || detail.Messages[2].CreatedAt != extra.CreatedAt ||
		detail.Messages[2].Status != domain.MessageStatusComplete {
		t.Fatalf("inserted follow-up = %+v", detail.Messages[2])
	}
	if detail.Session.UpdatedAt == oldTime {
		t.Fatal("FinishGeneration did not update session timestamp")
	}
	assertTimestamp(t, detail.Session.UpdatedAt)
	if exists, err := st.HasMessage(extra.ID); err != nil || !exists {
		t.Fatalf("HasMessage(extra) = %v, %v", exists, err)
	}

	primary.Content = "changed after commit"
	if err := st.FinishGeneration(session.ID, []domain.Message{primary}); err == nil || err.Error() != "Generation no longer streaming" {
		t.Fatalf("second FinishGeneration error = %v", err)
	}
	detail, _ = st.GetSession(session.ID)
	if detail.Messages[1].Content != "第一段" {
		t.Fatal("failed second finish modified content")
	}

	nextID := "88888888-8888-4888-8888-888888888888"
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}
	_, nextAssistant, err := st.StartGeneration(session.ID, nextID, "Next message", nil, "", "", "")
	if err != nil {
		t.Fatalf("next StartGeneration() error = %v", err)
	}
	detail, _ = st.GetSession(session.ID)
	if detail.Session.Title != " Hello world " {
		t.Fatalf("existing session title changed to %q", detail.Session.Title)
	}
	nextPrimary := nextAssistant
	nextPrimary.Content = "partial next"
	nextPrimary.Status = domain.MessageStatusStopped
	if err := st.FinishGeneration(session.ID, []domain.Message{nextPrimary}); err != nil {
		t.Fatalf("FinishGeneration(stopped) error = %v", err)
	}
	detail, _ = st.GetSession(session.ID)
	last := detail.Messages[len(detail.Messages)-1]
	if last.ID != nextID || last.Content != "partial next" || last.Status != domain.MessageStatusStopped {
		t.Fatalf("stopped generation message = %+v", last)
	}
}

func TestGenerationImagesSurviveRestart(t *testing.T) {
	pngURL := func(gray byte) string {
		frame := image.NewGray(image.Rect(0, 0, 1, 1))
		frame.Pix[0] = gray
		var data bytes.Buffer
		if err := png.Encode(&data, frame); err != nil {
			t.Fatal(err)
		}
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	}
	want := []string{pngURL(0), pngURL(255)}
	for _, tc := range []struct{ content, title string }{
		{"", "[图片]"},
		{"看这两张图", "看这两张图"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			dataDir := t.TempDir()
			st, err := Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			session, err := st.CreateSession()
			if err != nil {
				t.Fatal(err)
			}
			images := slices.Clone(want)
			user, assistant, err := st.StartGeneration(session.ID, "gen-1", tc.content, nil, "", "", "", images...)
			if err != nil {
				t.Fatal(err)
			}
			images[0] = ""
			if !slices.Equal(user.Images, want) || assistant.Images != nil || user.Content != tc.content {
				t.Fatal("expected an independent copy of images only on the user message")
			}
			if _, _, err := st.StartGeneration(session.ID, "gen-2", "", nil, "", "", "", want...); err == nil {
				t.Fatal("concurrent image turn must roll back")
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			detail, err := reopened.GetSession(session.ID)
			if err != nil || detail == nil || len(detail.Messages) != 2 || detail.Session.Title != tc.title {
				t.Fatalf("unexpected session after restart: %v", err)
			}
			if detail.Messages[0].Content != tc.content || !slices.Equal(detail.Messages[0].Images, want) ||
				detail.Messages[1].Images != nil || detail.Messages[1].Status != domain.MessageStatusFailed {
				t.Fatal("image turn changed during recovery")
			}
			positioned, err := reopened.GetSessionWithPositions(session.ID)
			if err != nil || positioned == nil || len(positioned.Messages) != 2 ||
				!slices.Equal(positioned.Messages[0].Images, want) || positioned.Messages[1].Images != nil {
				t.Fatalf("positioned history lost or misplaced images: %v", err)
			}
		})
	}
}

func TestStartGenerationTruncatesTitleByUnicodeCharacters(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	emoji := strings.Repeat("😀", 61)
	if _, _, err := st.StartGeneration(session.ID, "99999999-9999-4999-8999-999999999999", emoji, nil, "", "", ""); err != nil {
		t.Fatalf("StartGeneration() error = %v", err)
	}
	detail, err := st.GetSession(session.ID)
	if err != nil || detail == nil {
		t.Fatalf("GetSession() = %+v, %v", detail, err)
	}
	if detail.Session.Title != strings.Repeat("😀", 60) || len([]rune(detail.Session.Title)) != 60 {
		t.Fatalf("emoji title = %q (%d runes), want 60 code points", detail.Session.Title, len([]rune(detail.Session.Title)))
	}
}

func TestFinishGenerationRollsBackOnInvalidFollowUp(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	const oldTime = "2006-01-02T03:04:05.006Z"
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}
	_, assistant, err := st.StartGeneration(session.ID, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "Original", nil, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("UPDATE sessions SET updated_at = ? WHERE id = ?", oldTime, session.ID); err != nil {
		t.Fatal(err)
	}
	primary := assistant
	primary.Content = "must roll back"
	primary.Status = domain.MessageStatusComplete
	badExtra := domain.Message{
		ID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Role: "user", Content: "not assistant",
		Status: domain.MessageStatusComplete, CreatedAt: "2026-01-02T03:04:06.000Z",
	}
	err = st.FinishGeneration(session.ID, []domain.Message{primary, badExtra})
	if err == nil || err.Error() != "Only assistant messages can follow a reply" {
		t.Fatalf("FinishGeneration(invalid follow-up) error = %v", err)
	}
	detail, err := st.GetSession(session.ID)
	if err != nil || detail == nil || len(detail.Messages) != 2 {
		t.Fatalf("GetSession() after rollback = %+v, %v", detail, err)
	}
	if detail.Messages[1].Content != "" || detail.Messages[1].Status != domain.MessageStatusStreaming {
		t.Fatalf("primary was not rolled back: %+v", detail.Messages[1])
	}
	if detail.Session.UpdatedAt != oldTime {
		t.Fatalf("session timestamp was not rolled back: %q", detail.Session.UpdatedAt)
	}
	if exists, err := st.HasMessage(badExtra.ID); err != nil || exists {
		t.Fatalf("invalid follow-up was persisted: %v, %v", exists, err)
	}

	if err := st.FinishGeneration(session.ID, nil); err == nil || err.Error() != "Generation produced no messages" {
		t.Fatalf("FinishGeneration(empty) error = %v", err)
	}
	streamingPrimary := assistant
	streamingPrimary.Status = domain.MessageStatusStreaming
	if err := st.FinishGeneration(session.ID, []domain.Message{streamingPrimary}); err == nil || err.Error() != "Generation status must be terminal" {
		t.Fatalf("FinishGeneration(streaming) error = %v", err)
	}

	validExtra := domain.Message{
		ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", Role: "assistant", Content: "second",
		Status: domain.MessageStatusComplete, CreatedAt: "2026-01-02T03:04:06.000Z",
	}
	if err := st.FinishGeneration(session.ID, []domain.Message{primary, validExtra}); err != nil {
		t.Fatalf("FinishGeneration(valid) error = %v", err)
	}
	detail, _ = st.GetSession(session.ID)
	if len(detail.Messages) != 3 || detail.Messages[1].Content != "must roll back" || detail.Messages[1].Status != domain.MessageStatusComplete {
		t.Fatalf("valid finish after rollback = %+v", detail)
	}
}

func TestRecoveryAndAudioReplacement(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	oldAudio := &domain.MessageAudio{ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", DurationMs: 1200}
	genID := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	user, assistant, err := st.StartGeneration(session.ID, genID, "voice note", oldAudio, "user-1", "我", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("UPDATE messages SET content = ? WHERE id = ?", "partial reply", assistant.ID); err != nil {
		t.Fatal(err)
	}
	if exists, err := st.HasMessage(user.ID); err != nil || !exists {
		t.Fatalf("HasMessage(user) = %v, %v", exists, err)
	}
	if exists, err := st.HasMessage("ffffffff-ffff-4fff-8fff-ffffffffffff"); err != nil || exists {
		t.Fatalf("HasMessage(missing) = %v, %v", exists, err)
	}
	record, err := st.GetMessageRecord(user.ID)
	if err != nil || record == nil || record.ID != user.ID || record.Role != "user" || record.AudioID != oldAudio.ID {
		t.Fatalf("GetMessageRecord(user) = %+v, %v", record, err)
	}
	if record, err := st.GetMessageRecord("missing"); err != nil || record != nil {
		t.Fatalf("GetMessageRecord(missing) = %+v, %v", record, err)
	}

	replacement := domain.MessageAudio{ID: "12121212-1212-4212-8212-121212121212", DurationMs: 9876}
	previous, found, err := st.ReplaceMessageAudio(user.ID, replacement)
	if err != nil || !found || previous != oldAudio.ID {
		t.Fatalf("ReplaceMessageAudio() = %q, %v, %v", previous, found, err)
	}
	detail, err := st.GetSession(session.ID)
	if err != nil || detail == nil || len(detail.Messages) != 2 || detail.Messages[0].Audio == nil ||
		detail.Messages[0].Audio.ID != replacement.ID || detail.Messages[0].Audio.DurationMs != replacement.DurationMs {
		t.Fatalf("GetSession() after audio replacement = %+v, %v", detail, err)
	}
	if record, _ := st.GetMessageRecord(user.ID); record == nil || record.AudioID != replacement.ID {
		t.Fatalf("record after audio replacement = %+v", record)
	}
	if previous, found, err := st.ReplaceMessageAudio("missing", replacement); err != nil || found || previous != "" {
		t.Fatalf("ReplaceMessageAudio(missing) = %q, %v, %v", previous, found, err)
	}
	primary := assistant
	primary.Content = "final reply"
	primary.Status = domain.MessageStatusComplete
	if err := st.FinishGeneration(session.ID, []domain.Message{primary}); err != nil {
		t.Fatal(err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	reopened, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen = %v", err)
	}
	defer reopened.Close()
	detail, err = reopened.GetSession(session.ID)
	if err != nil || detail == nil || len(detail.Messages) != 2 {
		t.Fatalf("GetSession() after reopen = %+v, %v", detail, err)
	}
	// A completed generation is untouched by startup recovery.
	if detail.Messages[1].Status != domain.MessageStatusComplete || detail.Messages[1].Content != "final reply" {
		t.Fatalf("completed message after reopen = %+v", detail.Messages[1])
	}
	if backups := backupSnapshots(t, dataDir); len(backups) != 0 {
		t.Fatalf("ordinary reopen created a backup: %v", backups)
	}
}

func TestStartupFailsInterruptedStreamingMessage(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	genID := "abababab-abab-4bab-8bab-abababababab"
	_, assistant, err := st.StartGeneration(session.ID, genID, "interrupted", nil, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("UPDATE messages SET content = ? WHERE id = ?", "partial streamed text", assistant.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer reopened.Close()
	detail, err := reopened.GetSession(session.ID)
	if err != nil || detail == nil || len(detail.Messages) != 2 {
		t.Fatalf("GetSession() after recovery = %+v, %v", detail, err)
	}
	if detail.Messages[1].Status != domain.MessageStatusFailed || detail.Messages[1].Content != "partial streamed text" {
		t.Fatalf("recovered message = %+v", detail.Messages[1])
	}
	// A recovered session accepts a new generation.
	if _, _, err := reopened.StartGeneration(session.ID, "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd", "new", nil, "", "", ""); err != nil {
		t.Fatalf("StartGeneration after recovery = %v", err)
	}
}
