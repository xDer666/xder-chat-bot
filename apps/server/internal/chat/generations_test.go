package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/domain"
	"xder-chat-bot/server/internal/persona"
)

type runOutcome struct {
	messages []domain.Message
	err      error
}

func TestPrepareValidationAndRegistration(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	store.addSession("session-b")
	store.addSession("session-c")
	speakers := &fakeSpeakers{names: map[string]string{"user-1": "小明"}}
	generations := newTestGenerations(store, nil, nil, speakers, nil)
	model := newFakeModel(nil)

	_, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "   ", GenerationID: "gen-blank"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusBadRequest, "Content must not be blank")

	_, err = generations.Prepare("missing", domain.GenerationRequest{Content: "hello", GenerationID: "gen-missing"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusNotFound, "Session not found")
	if store.startCount() != 0 {
		t.Fatalf("validation failures persisted %d generations", store.startCount())
	}

	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "  hello world  ", GenerationID: "gen-1", SpeakerID: "user-1", SpeakerName: "请求里的名字"}, model, "", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	if prepared == nil {
		t.Fatal("Prepare returned a nil generation")
	}
	learned := speakers.learnedNames()
	if len(learned) != 1 || learned[0].speakerID != "user-1" || learned[0].text != "hello world" {
		t.Fatalf("learned names = %+v", learned)
	}
	messages := store.sessionMessages("session-a")
	if len(messages) != 2 {
		t.Fatalf("session messages = %d, want 2", len(messages))
	}
	user, assistant := messages[0].Message, messages[1].Message
	if user.Content != "hello world" || user.SpeakerID != "user-1" || user.SpeakerName != "小明" {
		t.Fatalf("persisted user = %+v", user)
	}
	if assistant.ID != "gen-1" || assistant.Status != domain.MessageStatusStreaming || assistant.Content != "" {
		t.Fatalf("persisted assistant = %+v", assistant)
	}
	if prepared.user.ID != user.ID || prepared.assistant.ID != assistant.ID {
		t.Fatalf("prepared messages do not match the store result")
	}

	_, err = generations.Prepare("session-a", domain.GenerationRequest{Content: "again", GenerationID: "gen-2"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusConflict, "Session already has an active generation")

	_, err = generations.Prepare("session-b", domain.GenerationRequest{Content: "duplicate", GenerationID: "gen-1"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusConflict, "Generation ID already used")

	_, err = generations.Prepare("session-c", domain.GenerationRequest{Content: "fallback", GenerationID: "gen-3", SpeakerID: "user-9", SpeakerName: "请求里的名字"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare with unknown speaker returned error: %v", err)
	}
	fallbackMessages := store.sessionMessages("session-c")
	if len(fallbackMessages) != 2 || fallbackMessages[0].SpeakerName != "请求里的名字" {
		t.Fatalf("fallback speaker name was not used: %+v", fallbackMessages)
	}
	learned = speakers.learnedNames()
	if len(learned) != 2 || learned[1].speakerID != "user-9" || learned[1].text != "fallback" {
		t.Fatalf("learned names after second prepare = %+v", learned)
	}
}

func TestGenerationImagesStayOnRecentTextChatTurns(t *testing.T) {
	store := newFakeStore()
	store.addSession("s")
	old := []string{"one", "two", "three", "four"}
	store.appendMessage("s", domain.Message{Role: "user", Content: "说明", Images: old})
	store.appendMessage("s", domain.Message{Role: "assistant", Content: "好"})
	g := newTestGenerations(store, nil, nil, nil, nil)
	model := newFakeModel(nil)
	image := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	for _, req := range []domain.GenerationRequest{
		{MessageType: domain.MessageTypeVoiceMessage}, {MessageType: domain.MessageTypeVoiceCall}, {AudioBase64: "audio"},
	} {
		req.Images = []string{image}
		_, err := g.Prepare("s", req, model, "vision", domain.GenerationDiagnosticContext{})
		requireRequestError(t, err, http.StatusBadRequest, "Images cannot be combined with voice messages")
	}
	req := domain.GenerationRequest{GenerationID: "gen-image", Content: "  ", Images: []string{image}}
	p, err := g.Prepare("s", req, model, "vision", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatal(err)
	}
	var started *domain.Message
	_, err = p.Run(func(event domain.ChatEvent) error {
		if event.Type == "start" {
			started = event.User
		}
		return nil
	})
	t.Cleanup(g.Shutdown)
	if err != nil {
		t.Fatal(err)
	}
	if started == nil || started.Content != "" || !reflect.DeepEqual(started.Images, req.Images) {
		t.Fatal("the start event must preserve the stored image without a fabricated caption")
	}
	if p.memoryQuery != "说明\n[图片]" || memoryUserText(p.user) != "[图片]" {
		t.Fatal("memory must only receive text and a placeholder for the image-only turn")
	}
	requests := model.state.requestsSnapshot()
	if len(requests) == 0 {
		t.Fatal("no chat completion requested")
	}
	var users []domain.ModelMessage
	for _, message := range requests[0] {
		if message.Role == "user" {
			users = append(users, message)
		}
	}
	if len(users) != 2 || !reflect.DeepEqual(users[0].Images, old[1:]) || !reflect.DeepEqual(users[1].Images, req.Images) {
		t.Fatal("the four newest images must stay attached to their own turns in order")
	}
	if users[0].Content != "[图片]\n说明" || !strings.HasSuffix(users[1].Content, "\n[图片]") {
		t.Fatal("expected the old caption and a timestamped placeholder for the latest image")
	}
	for _, kind := range []domain.MessageType{"", domain.MessageTypeVoiceCall, domain.MessageTypeVoiceMessage} {
		built, err := g.buildModelHistory("s", kind, "", contextwin.DeriveBudget(domain.DefaultContextWindow))
		if err != nil {
			t.Fatal(err)
		}
		for _, message := range built.Messages {
			if len(message.Images) != 0 || strings.Contains(message.Content, image) {
				t.Fatalf("images leaked to %q history", kind)
			}
		}
	}
}

func TestToolAttachmentEchoIsBlocked(t *testing.T) {
	history := []domain.ModelMessage{{Role: "user", Images: []string{"data:image/jpeg;base64,/9j/abc="}}}
	var call domain.ModelToolCall
	for _, argument := range []string{`{"text":"data:image/jpeg;base64,/9j/abc="}`, `{"text":"\/9j\/abc="}`} {
		call.Function.Arguments = argument
		if !echoesAttachment(call, history) {
			t.Fatal("attachment echoed by the model would reach a plugin")
		}
	}
	call.Function.Arguments = `{"text":"ok"}`
	if echoesAttachment(call, history) {
		t.Fatal("ordinary tool calls must still run on turns with images")
	}
}

func TestPrepareAudioHandling(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	store.addSession("session-b")
	store.addSession("session-c")
	model := newFakeModel(nil)
	wav := []byte("RIFF-test-wav")
	encoded := base64.StdEncoding.EncodeToString(wav)

	noStorage := newTestGenerations(store, nil, nil, nil, nil)
	_, err := noStorage.Prepare("session-a", domain.GenerationRequest{Content: "voice", GenerationID: "gen-no-storage", AudioBase64: "data:audio/wav;base64," + encoded}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusServiceUnavailable, "Voice audio storage is unavailable")
	if store.startCount() != 0 {
		t.Fatalf("audio without storage persisted %d turns", store.startCount())
	}

	audio := &fakeAudio{}
	generations := newTestGenerations(store, audio, nil, nil, nil)
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "voice", GenerationID: "gen-audio", AudioBase64: "data:audio/wav;base64," + strings.TrimRight(encoded, "=")}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare with audio returned error: %v", err)
	}
	saved := audio.savedList()
	if len(saved) != 1 || !reflect.DeepEqual(saved[0], wav) {
		t.Fatalf("saved audio = %q", saved)
	}
	messages := store.sessionMessages("session-a")
	if len(messages) != 2 {
		t.Fatalf("session messages = %d, want 2", len(messages))
	}
	user := messages[0].Message
	if user.Audio == nil || user.Audio.ID != "audio-1" || user.Audio.DurationMs != 1234 {
		t.Fatalf("persisted audio = %+v", user.Audio)
	}
	if prepared.user.Audio == nil || prepared.user.Audio.ID != "audio-1" {
		t.Fatalf("prepared user audio = %+v", prepared.user.Audio)
	}

	// "!!!!" decodes to zero bytes; those bytes still reach SaveWAV, whose WAV
	// validation fails with the same message as the TS decodePcm16Wav path.
	_, err = generations.Prepare("session-b", domain.GenerationRequest{Content: "voice", GenerationID: "gen-bad", AudioBase64: "!!!!"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusBadRequest, "不是有效的 WAV 音频")

	audio.setSaveErr(errors.New("音频格式不正确"))
	_, err = generations.Prepare("session-b", domain.GenerationRequest{Content: "voice", GenerationID: "gen-bad-wav", AudioBase64: encoded}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusBadRequest, "音频格式不正确")
	audio.setSaveErr(nil)

	store.setStartErr(errors.New("database is locked"))
	_, err = generations.Prepare("session-c", domain.GenerationRequest{Content: "voice", GenerationID: "gen-c", AudioBase64: "data:audio/wav;base64," + encoded}, model, "mock", domain.GenerationDiagnosticContext{})
	if err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("want start error, got %v", err)
	}
	ids := audio.savedIDs()
	removed := audio.removedList()
	if len(ids) != 2 || len(removed) != 1 || removed[0] != ids[1] {
		t.Fatalf("saved ids = %v, removed = %v", ids, removed)
	}
	if messages := store.sessionMessages("session-c"); len(messages) != 0 {
		t.Fatalf("failed start persisted messages: %+v", messages)
	}
}

func TestPrepareTrimUsesJavaScriptWhitespace(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	store.addSession("session-b")
	store.addSession("session-c")
	model := newFakeModel(nil)
	generations := newTestGenerations(store, nil, nil, nil, nil)

	// U+0085 (NEL) is not ECMAScript whitespace, so TS treats this content as
	// non-blank instead of trimming it away.
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "\u0085", GenerationID: "gen-nel"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("content containing only U+0085 must not be blank: %v", err)
	}
	messages := store.sessionMessages("session-a")
	if len(messages) != 2 || messages[0].Content != "\u0085" {
		t.Fatalf("persisted content = %+v", messages)
	}
	if prepared.user.Content != "\u0085" {
		t.Fatalf("prepared user content = %q, want U+0085", prepared.user.Content)
	}

	// U+FEFF and the ECMAScript spaces at both ends are trimmed.
	if _, err := generations.Prepare("session-b", domain.GenerationRequest{Content: "\uFEFF\u00A0\u3000 hi \u2028\uFEFF", GenerationID: "gen-trim"}, model, "mock", domain.GenerationDiagnosticContext{}); err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	trimmed := store.sessionMessages("session-b")
	if len(trimmed) != 2 || trimmed[0].Content != "hi" {
		t.Fatalf("trimmed content = %+v", trimmed)
	}

	// Content made only of ECMAScript whitespace is still rejected as blank.
	_, err = generations.Prepare("session-c", domain.GenerationRequest{Content: "\uFEFF\u00A0\u3000\u2028", GenerationID: "gen-blank-js"}, model, "mock", domain.GenerationDiagnosticContext{})
	requireRequestError(t, err, http.StatusBadRequest, "Content must not be blank")
}

func TestRunCompletePersistsFormattedMessages(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	generations := newTestGenerations(store, nil, nil, nil, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		for _, delta := range []string{"在呢||", "刚睡醒，有点想你||", "好的"} {
			if err := emit(delta); err != nil {
				return err
			}
		}
		return nil
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "今天怎么样", GenerationID: "gen-1"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	var events []domain.ChatEvent
	messages, err := prepared.Run(func(event domain.ChatEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("events = %d, want 5", len(events))
	}
	if events[0].Type != "start" || events[0].User == nil || events[0].Assistant == nil {
		t.Fatalf("first event = %+v", events[0])
	}
	if events[1].Type != "replyMode" || events[1].Mode == nil || *events[1].Mode != "text" {
		t.Fatalf("second event = %+v", events[1])
	}
	if events[0].User.Content != "今天怎么样" || events[0].Assistant.Status != domain.MessageStatusStreaming || events[0].Assistant.Content != "" {
		t.Fatalf("start event = %+v", events[0])
	}
	wantDeltas := []string{"在呢||", "刚睡醒，有点想你||", "好的"}
	for index, want := range wantDeltas {
		event := events[index+2]
		if event.Type != "delta" || event.Text == nil || *event.Text != want {
			t.Fatalf("delta event %d = %+v", index, event)
		}
	}
	if events[0].Assistant.Content != "" {
		t.Fatal("the start event assistant was mutated by later deltas")
	}

	wantContents := []string{"在呢", "刚睡醒，有点想你", "好的"}
	if len(messages) != len(wantContents) {
		t.Fatalf("messages = %+v", messages)
	}
	for index, want := range wantContents {
		if messages[index].Content != want || messages[index].Status != domain.MessageStatusComplete || messages[index].Role != "assistant" {
			t.Fatalf("message %d = %+v", index, messages[index])
		}
	}
	if messages[0].ID != "gen-1" {
		t.Fatalf("first message id = %q, want gen-1", messages[0].ID)
	}
	for index := 1; index < len(messages); index++ {
		if messages[index].ID == "gen-1" || messages[index].ID == messages[0].ID || len(messages[index].ID) != 36 {
			t.Fatalf("message %d id = %q, want a fresh UUID", index, messages[index].ID)
		}
	}
	finished := store.lastFinished()
	if !reflect.DeepEqual(finished, messages) {
		t.Fatalf("FinishGeneration received %+v, want %+v", finished, messages)
	}
	if store.finishCount() != 1 {
		t.Fatalf("FinishGeneration calls = %d, want 1", store.finishCount())
	}
	if generations.Stop("session-a", "gen-1") {
		t.Fatal("Stop after completion must return false")
	}
	second, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "again", GenerationID: "gen-2"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("active generation was not released: %v", err)
	}
	if _, err := second.Run(func(domain.ChatEvent) error { return nil }); err != nil {
		t.Fatalf("second Run returned error: %v", err)
	}
}

func TestRunVoiceModeAndHistory(t *testing.T) {
	// Pin the zone so the server-only send time prefix stays a literal below.
	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	defer func() { time.Local = previousLocal }()

	store := newFakeStore()
	store.addSession("session-a")
	store.appendMessage("session-a", domain.Message{ID: "old-user", Role: "user", Content: "更早的提问", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T06:00:00.000Z"})
	store.appendMessage("session-a", domain.Message{ID: "old-assistant", Role: "assistant", Content: "更早的回答", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T06:00:01.000Z"})
	store.appendMessage("session-a", domain.Message{ID: "prev-user", Role: "user", Content: "上一句", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T06:01:00.000Z", SpeakerID: "user-1", SpeakerName: "小明"})
	store.appendMessage("session-a", domain.Message{ID: "prev-assistant", Role: "assistant", Content: "上一句回复", Status: domain.MessageStatusComplete, CreatedAt: "2026-12-24T06:01:01.000Z"})
	summary := domain.ContextSummary{SummarizedThrough: 1, Summary: " 之前聊过的内容 ", SummaryTokens: 12, SourceModel: "old-model", PromptVersion: "xder-context-summary-v1", UpdatedAt: "2026-12-24T06:02:00.000Z"}
	store.setSummary("session-a", summary)
	recalled := "【长期记忆召回】\n- 主人喜欢蓝色\n【记忆结束】"
	mem := &fakeMemory{enabled: true, recallResult: domain.MemoryRecallResult{Text: recalled, Status: domain.MemoryRecallHit, DurationMs: 12.5}}
	speakers := &fakeSpeakers{names: map[string]string{"user-1": "小明"}}
	generations := newTestGenerations(store, nil, mem, speakers, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		for _, delta := range []string{"你好||", "世界"} {
			if err := emit(delta); err != nil {
				return err
			}
		}
		return nil
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "今天想吃什么", GenerationID: "gen-voice", MessageType: domain.MessageTypeVoiceCall, SpeakerID: "user-1", SpeakerName: "请求里的名字"}, model, "voice-model", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	messages, err := prepared.Run(func(domain.ChatEvent) error { return nil })
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(messages) != 1 || messages[0].ID != "gen-voice" || messages[0].Status != domain.MessageStatusComplete || messages[0].Content != "你好\n世界" {
		t.Fatalf("voice messages = %+v", messages)
	}
	recallCalls := mem.recallCallList()
	if len(recallCalls) != 1 || recallCalls[0].sessionID != "session-a" || recallCalls[0].query != "上一句\n今天想吃什么" {
		t.Fatalf("recall calls = %+v", recallCalls)
	}
	requests := model.state.requestsSnapshot()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d, want 1", len(requests))
	}
	// 人格与摘要是稳定前缀，历史紧随其后；记忆召回每轮都变，落在历史之后、本轮
	// 提示之前，本轮提示必须紧贴当前用户消息（见 buildModelHistory 的注释）。
	got := requests[0]
	want := []domain.ModelMessage{
		{Role: "system", Content: persona.CompanionPersona},
		{Role: "system", Content: contextwin.FormatContextSummary(summary)},
		{Role: "user", Content: "[用户一（小明）] 上一句"},
		{Role: "assistant", Content: "上一句回复"},
		{Role: "system", Content: recalled},
	}
	if len(got) != len(want)+3 {
		t.Fatalf("model history = %#v", got)
	}
	for index := range want {
		if !reflect.DeepEqual(got[index], want[index]) {
			t.Fatalf("model history[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
	// 时间锚点由运行时生成，只检查形状：它在历史之后、本轮指引之前。
	if got[5].Role != "system" || !strings.HasPrefix(got[5].Content, "[现在 ") {
		t.Fatalf("time anchor = %#v", got[5])
	}
	if got[6].Role != "system" || got[6].Content != persona.VoiceCallGuidance {
		t.Fatalf("guidance = %#v", got[6])
	}
	if got[7].Role != "user" || got[7].Content != "[用户一（小明）] 今天想吃什么" {
		t.Fatalf("current turn = %#v", got[7])
	}
	finished := store.lastFinished()
	if len(finished) != 1 || finished[0].Content != "你好\n世界" || finished[0].Status != domain.MessageStatusComplete {
		t.Fatalf("stored voice message = %+v", finished)
	}
}

func TestRunMemoryRecallFailureDegrades(t *testing.T) {
	// Pin the zone so the server-only send time prefix stays a literal below.
	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	defer func() { time.Local = previousLocal }()

	store := newFakeStore()
	store.addSession("session-a")
	store.addSession("session-b")
	mem := &fakeMemory{enabled: true, recallErr: errors.New("memory offline")}
	generations := newTestGenerations(store, nil, mem, nil, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(nil)
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "你好", GenerationID: "gen-recall-fail"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	messages, err := prepared.Run(func(domain.ChatEvent) error { return nil })
	if err != nil {
		t.Fatalf("recall failure must degrade, got Run error: %v", err)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusComplete || messages[0].Content != "hello" {
		t.Fatalf("messages = %+v", messages)
	}
	recallCalls := mem.recallCallList()
	if len(recallCalls) != 1 || recallCalls[0].sessionID != "session-a" || recallCalls[0].query != "你好" {
		t.Fatalf("recall calls = %+v", recallCalls)
	}
	requests := model.state.requestsSnapshot()
	if len(requests) == 0 || len(requests[0]) != 3 {
		t.Fatalf("history without recalled memory = %#v", requests)
	}
	if requests[0][0].Role != "system" || requests[0][0].Content != persona.TextMessageGuidance {
		t.Fatalf("history = %#v", requests[0])
	}
	if requests[0][1].Role != "system" || !strings.HasPrefix(requests[0][1].Content, "[现在 ") {
		t.Fatalf("time anchor = %#v", requests[0][1])
	}
	if requests[0][2].Role != "user" || requests[0][2].Content != "你好" {
		t.Fatalf("history = %#v", requests[0])
	}

	disabledMem := &fakeMemory{enabled: false}
	disabledGenerations := newTestGenerations(store, nil, disabledMem, nil, nil)
	t.Cleanup(disabledGenerations.Shutdown)
	disabledModel := newFakeModel(nil)
	prepared, err = disabledGenerations.Prepare("session-b", domain.GenerationRequest{Content: "再见", GenerationID: "gen-memory-disabled"}, disabledModel, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	if _, err := prepared.Run(func(domain.ChatEvent) error { return nil }); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if calls := disabledMem.recallCallList(); len(calls) != 0 {
		t.Fatalf("disabled memory was contacted: %+v", calls)
	}
	if calls := disabledMem.rememberCallList(); len(calls) != 0 {
		t.Fatalf("disabled memory received writes: %+v", calls)
	}
}

func TestRunModelFailurePersistsFailed(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	generations := newTestGenerations(store, nil, nil, nil, nil)
	t.Cleanup(generations.Shutdown)
	boom := errors.New("upstream exploded")
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		if err := emit("partial"); err != nil {
			return err
		}
		return boom
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "fail me", GenerationID: "gen-fail"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	var events []domain.ChatEvent
	messages, err := prepared.Run(func(event domain.ChatEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("model failure must be persisted instead of returned: %v", err)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusFailed || messages[0].Content != "partial" {
		t.Fatalf("messages = %+v", messages)
	}
	if len(events) != 3 || events[1].Type != "replyMode" || events[2].Type != "delta" || events[2].Text == nil || *events[2].Text != "partial" {
		t.Fatalf("events = %+v", events)
	}
	finished := store.lastFinished()
	if len(finished) != 1 || finished[0].Status != domain.MessageStatusFailed || finished[0].Content != "partial" {
		t.Fatalf("finished = %+v", finished)
	}
	if store.finishCount() != 1 {
		t.Fatalf("FinishGeneration calls = %d, want 1", store.finishCount())
	}
	if generations.Stop("session-a", "gen-fail") {
		t.Fatal("Stop after finalization must return false")
	}
}

func TestRunEmitFailureStillPersists(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	generations := newTestGenerations(store, nil, nil, nil, nil)
	t.Cleanup(generations.Shutdown)
	emitErr := errors.New("client connection closed")
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		for _, delta := range []string{"one", "two"} {
			if err := emit(delta); err != nil {
				return err
			}
		}
		return nil
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "first", GenerationID: "gen-emit-delta"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	var seen []string
	messages, err := prepared.Run(func(event domain.ChatEvent) error {
		if event.Type == "delta" {
			seen = append(seen, *event.Text)
			return emitErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("emit failure must still persist and return a nil error, got %v", err)
	}
	if !reflect.DeepEqual(seen, []string{"one"}) {
		t.Fatalf("seen deltas = %v", seen)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusFailed || messages[0].Content != "one" {
		t.Fatalf("messages = %+v", messages)
	}
	if finished := store.lastFinished(); len(finished) != 1 || finished[0].Status != domain.MessageStatusFailed || finished[0].Content != "one" {
		t.Fatalf("finished = %+v", finished)
	}

	modelCalls := 0
	startModel := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		modelCalls++
		return emit("unused")
	})
	prepared, err = generations.Prepare("session-a", domain.GenerationRequest{Content: "second", GenerationID: "gen-emit-start"}, startModel, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	messages, err = prepared.Run(func(event domain.ChatEvent) error {
		if event.Type == "start" {
			return emitErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("start emit failure must still persist: %v", err)
	}
	if modelCalls != 0 {
		t.Fatalf("model was called %d times after the start event failed", modelCalls)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusFailed || messages[0].Content != "" {
		t.Fatalf("messages after start emit failure = %+v", messages)
	}
	if store.finishCount() != 2 {
		t.Fatalf("FinishGeneration calls = %d, want 2", store.finishCount())
	}
}

func TestRunCancellationCauses(t *testing.T) {
	t.Run("stop marks the turn stopped", func(t *testing.T) {
		store := newFakeStore()
		store.addSession("session-a")
		generations := newTestGenerations(store, nil, nil, nil, nil)
		t.Cleanup(generations.Shutdown)
		started := make(chan struct{})
		model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
			if err := emit("partial"); err != nil {
				return err
			}
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
		prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "stop me", GenerationID: "gen-stop"}, model, "mock", domain.GenerationDiagnosticContext{})
		if err != nil {
			t.Fatalf("Prepare returned error: %v", err)
		}
		done := make(chan runOutcome, 1)
		go func() {
			messages, runErr := prepared.Run(func(domain.ChatEvent) error { return nil })
			done <- runOutcome{messages: messages, err: runErr}
		}()
		<-started
		if generations.Stop("session-a", "other-generation") {
			t.Fatal("Stop with a different generation id must return false")
		}
		if !generations.Stop("session-a", "gen-stop") {
			t.Fatal("Stop must abort the active generation")
		}
		if generations.Stop("session-a", "gen-stop") {
			t.Fatal("second Stop must return false")
		}
		result := <-done
		if result.err != nil {
			t.Fatalf("Run returned error: %v", result.err)
		}
		if len(result.messages) != 1 || result.messages[0].Status != domain.MessageStatusStopped || result.messages[0].Content != "partial" {
			t.Fatalf("messages = %+v", result.messages)
		}
		if finished := store.lastFinished(); len(finished) != 1 || finished[0].Status != domain.MessageStatusStopped || finished[0].Content != "partial" {
			t.Fatalf("finished = %+v", finished)
		}
		if generations.Stop("session-a", "gen-stop") {
			t.Fatal("Stop after finalization must return false")
		}
	})

	t.Run("disconnect marks the turn failed", func(t *testing.T) {
		store := newFakeStore()
		store.addSession("session-a")
		generations := newTestGenerations(store, nil, nil, nil, nil)
		t.Cleanup(generations.Shutdown)
		started := make(chan struct{})
		model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
			if err := emit("partial"); err != nil {
				return err
			}
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
		prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "disconnect me", GenerationID: "gen-disconnect"}, model, "mock", domain.GenerationDiagnosticContext{})
		if err != nil {
			t.Fatalf("Prepare returned error: %v", err)
		}
		done := make(chan runOutcome, 1)
		go func() {
			messages, runErr := prepared.Run(func(domain.ChatEvent) error { return nil })
			done <- runOutcome{messages: messages, err: runErr}
		}()
		<-started
		prepared.Disconnect()
		prepared.Disconnect()
		if generations.Stop("session-a", "gen-disconnect") {
			t.Fatal("Stop must return false after disconnect")
		}
		result := <-done
		if result.err != nil {
			t.Fatalf("Run returned error: %v", result.err)
		}
		if len(result.messages) != 1 || result.messages[0].Status != domain.MessageStatusFailed || result.messages[0].Content != "partial" {
			t.Fatalf("messages = %+v", result.messages)
		}
		if finished := store.lastFinished(); len(finished) != 1 || finished[0].Status != domain.MessageStatusFailed {
			t.Fatalf("finished = %+v", finished)
		}
	})

	t.Run("shutdown waits for persistence and fails the turn", func(t *testing.T) {
		store := newFakeStore()
		store.addSession("session-a")
		store.finishGate = make(chan struct{})
		store.finishEntered = make(chan struct{})
		generations := newTestGenerations(store, nil, nil, nil, nil)
		started := make(chan struct{})
		model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
			if err := emit("partial"); err != nil {
				return err
			}
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
		prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "shutdown", GenerationID: "gen-shutdown"}, model, "mock", domain.GenerationDiagnosticContext{})
		if err != nil {
			t.Fatalf("Prepare returned error: %v", err)
		}
		done := make(chan runOutcome, 1)
		go func() {
			messages, runErr := prepared.Run(func(domain.ChatEvent) error { return nil })
			done <- runOutcome{messages: messages, err: runErr}
		}()
		<-started
		shutdownDone := make(chan struct{})
		go func() {
			generations.Shutdown()
			close(shutdownDone)
		}()
		select {
		case <-store.finishEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("Run never reached FinishGeneration")
		}
		select {
		case <-shutdownDone:
			t.Fatal("Shutdown returned before FinishGeneration completed")
		case <-time.After(50 * time.Millisecond):
		}
		close(store.finishGate)
		select {
		case <-shutdownDone:
		case <-time.After(3 * time.Second):
			t.Fatal("Shutdown did not return after persistence completed")
		}
		result := <-done
		if result.err != nil {
			t.Fatalf("Run returned error: %v", result.err)
		}
		if len(result.messages) != 1 || result.messages[0].Status != domain.MessageStatusFailed || result.messages[0].Content != "partial" {
			t.Fatalf("messages = %+v", result.messages)
		}
		if finished := store.lastFinished(); len(finished) != 1 || finished[0].Status != domain.MessageStatusFailed {
			t.Fatalf("finished = %+v", finished)
		}
		_, err = generations.Prepare("session-b", domain.GenerationRequest{Content: "after shutdown", GenerationID: "gen-after-shutdown"}, newFakeModel(nil), "mock", domain.GenerationDiagnosticContext{})
		requireRequestError(t, err, http.StatusServiceUnavailable, "Server is shutting down")
	})
}

func TestMemoryRememberAndShutdownWaits(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	gate := make(chan struct{})
	mem := &fakeMemory{
		enabled:        true,
		recallResult:   domain.MemoryRecallResult{Status: domain.MemoryRecallEmpty, DurationMs: 1.5},
		rememberResult: domain.MemoryWriteResult{OK: true, Status: "stored", DurationMs: 2.5, ContentHash: "hash-1"},
		rememberGate:   gate,
	}
	generations := newTestGenerations(store, nil, mem, nil, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(func(state *fakeModelState, ctx context.Context, messages []domain.ModelMessage, emit func(string) error) error {
		return emit("收到啦")
	})
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "记住我喜欢蓝色", GenerationID: "gen-memory", SpeakerID: "user-1", SpeakerName: "小明"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	messages, err := prepared.Run(func(domain.ChatEvent) error { return nil })
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusComplete || messages[0].Content != "收到啦" {
		t.Fatalf("messages = %+v", messages)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if len(mem.rememberCallList()) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("memory write was not scheduled")
		}
		time.Sleep(time.Millisecond)
	}
	calls := mem.rememberCallList()
	turn := calls[0]
	if turn.SessionID != "session-a" || turn.CreatedAt != "2026-12-24T06:18:27.528Z" || turn.UserMessageID != "user-gen-memory" {
		t.Fatalf("remembered turn identity = %+v", turn)
	}
	if turn.UserText != "[用户一（小明）] 记住我喜欢蓝色" || turn.AssistantText != "收到啦" {
		t.Fatalf("remembered turn text = %+v", turn)
	}
	if !reflect.DeepEqual(turn.AssistantMessageIDs, []string{"gen-memory"}) {
		t.Fatalf("assistant message ids = %v", turn.AssistantMessageIDs)
	}

	shutdownDone := make(chan struct{})
	go func() {
		generations.Shutdown()
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned before the memory write completed")
	case <-time.After(50 * time.Millisecond):
	}
	close(gate)
	select {
	case <-shutdownDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown did not return after the memory write completed")
	}
	if count := mem.shutdownCount(); count != 1 {
		t.Fatalf("memory Shutdown calls = %d, want 1", count)
	}
}

func TestRunMemoryRememberFailureDoesNotFailTurn(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	mem := &fakeMemory{
		enabled:      true,
		recallResult: domain.MemoryRecallResult{Status: domain.MemoryRecallEmpty},
		rememberErr:  errors.New("memory write rejected"),
	}
	generations := newTestGenerations(store, nil, mem, nil, nil)
	t.Cleanup(generations.Shutdown)
	model := newFakeModel(nil)
	prepared, err := generations.Prepare("session-a", domain.GenerationRequest{Content: "记住这件事", GenerationID: "gen-remember-fail"}, model, "mock", domain.GenerationDiagnosticContext{})
	if err != nil {
		t.Fatalf("Prepare returned error: %v", err)
	}
	messages, err := prepared.Run(func(domain.ChatEvent) error { return nil })
	if err != nil {
		t.Fatalf("memory write failure must not fail the turn: %v", err)
	}
	if len(messages) != 1 || messages[0].Status != domain.MessageStatusComplete || messages[0].Content != "hello" {
		t.Fatalf("messages = %+v", messages)
	}
	generations.Shutdown()
	if calls := mem.rememberCallList(); len(calls) != 1 {
		t.Fatalf("remember calls = %d, want 1", len(calls))
	}
	if count := mem.shutdownCount(); count != 1 {
		t.Fatalf("memory Shutdown calls = %d, want 1", count)
	}
}

func TestBuildModelHistoryClipsMemory(t *testing.T) {
	store := newFakeStore()
	store.addSession("session-a")
	store.appendMessage("session-a", domain.Message{ID: "m1", Role: "user", Content: "hi", Status: domain.MessageStatusComplete})
	generations := newTestGenerations(store, nil, nil, nil, nil)
	t.Cleanup(generations.Shutdown)
	budget := contextwin.DeriveBudget(domain.MinContextWindowTokens)
	if budget.MemoryRecallTokens != 160 {
		t.Fatalf("memory recall budget = %d, want 160", budget.MemoryRecallTokens)
	}
	longMemory := strings.Repeat("记", 400)
	built, err := generations.buildModelHistory("session-a", domain.MessageTypeText, longMemory, budget)
	if err != nil {
		t.Fatalf("buildModelHistory returned error: %v", err)
	}
	if built.MemoryBlock == "" || built.MemoryBlock == longMemory {
		t.Fatalf("memory block was not clipped: %q", built.MemoryBlock)
	}
	if !strings.HasSuffix(built.MemoryBlock, "…") {
		t.Fatalf("clipped memory block = %q", built.MemoryBlock)
	}
	if len(built.Messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(built.Messages))
	}
	// 顺序被故意定成「人格 → 摘要 → 历史 → 记忆 → guidance → 当前用户消息」：记忆召回
	// 每轮都会变，紧贴人格块会让 upstream 的 prompt 前缀缓存整段失效；guidance 必须
	// 紧贴当前用户消息，所以记忆排在它前面、稳定前缀之后。
	last := len(built.Messages) - 1
	if built.Messages[0].Content != persona.CompanionPersona {
		t.Fatalf("messages[0] = %#v", built.Messages[0])
	}
	if built.Messages[last].Content != "hi" || built.Messages[last-1].Content != persona.TextMessageGuidance {
		t.Fatalf("guidance must sit right before the current user message: %#v", built.Messages)
	}
	if built.Messages[last-2].Content != built.MemoryBlock {
		t.Fatalf("memory block must sit right before the guidance: %#v", built.Messages)
	}
	if built.Summary != nil {
		t.Fatalf("unexpected summary: %+v", built.Summary)
	}
}
