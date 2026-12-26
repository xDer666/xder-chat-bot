package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envForDataDir(dataDir string) envSource {
	values := map[string]string{"XDER_DATA_DIR": dataDir}
	return envSource{
		goos: "linux",
		lookupEnv: func(name string) (string, bool) {
			value, ok := values[name]
			return value, ok
		},
		home: func() (string, error) { return dataDir, nil },
	}
}

func writeRawLog(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", filename, err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", filename, err)
	}
}

func writeJSONLines(t *testing.T, filename string, records ...map[string]any) {
	t.Helper()
	var builder strings.Builder
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("marshal fixture record: %v", err)
		}
		builder.Write(data)
		builder.WriteByte('\n')
	}
	writeRawLog(t, filename, builder.String())
}

func completeSnapshot(generationID string) map[string]any {
	return map[string]any{
		"type":          "turn_snapshot",
		"generationId":  generationID,
		"sessionId":     "session-old",
		"startedAt":     "2026-12-24T09:59:59.000Z",
		"completedAt":   "2026-12-24T10:00:00.000Z",
		"durationMs":    1000,
		"status":        "complete",
		"persisted":     true,
		"requestId":     "req-old",
		"voice":         false,
		"model":         map[string]any{"mode": "openai", "name": "model-old", "hasApiKey": true},
		"memory": map[string]any{
			"recall": map[string]any{
				"status": "hit", "durationMs": 12, "returnedChars": 14,
				"httpStatus": 200, "returnedBlock": "recalled-block",
			},
			"injection": map[string]any{
				"injectedChars": 14, "injectedTokens": 5, "budgetTokens": 2000,
				"clippedByClient": false, "injectedBlock": "recalled-block",
			},
		},
		"context": map[string]any{
			"windowTokens": 100000, "estimatedTokensBeforeFit": 50, "estimatedTokensSent": 40,
			"inputHardLimitTokens": 92000, "droppedByEmergencyFit": 0, "summaryBoundary": 7,
			"summaryApplied": map[string]any{"version": "summary-v1"},
			"messageCounts":  map[string]any{"system": 2, "user": 1},
			"budget":         map[string]any{"windowTokens": 100000, "memoryRecallTokens": 2000},
		},
		"upstream": map[string]any{
			"attempts": []any{
				map[string]any{
					"attempt": 1, "status": 200, "ok": true, "reasoningEffort": "low",
					"durationMs": 50, "mediaType": "text/event-stream",
				},
			},
		},
		"request": map[string]any{
			"messages": []any{
				map[string]any{"role": "system", "content": "system-prompt"},
				map[string]any{"role": "user", "content": "hello-old"},
			},
		},
		"output":      map[string]any{"firstTokenDurationMs": 20, "assistantMessageIds": []any{generationID}},
		"memoryWrite": map[string]any{"status": "pending"},
	}
}

func failedSnapshot(generationID string) map[string]any {
	return map[string]any{
		"type":         "turn_snapshot",
		"generationId": generationID,
		"sessionId":    "session-new",
		"startedAt":    "2026-12-25T09:59:59.000Z",
		"completedAt":  "2026-12-25T10:00:00.000Z",
		"durationMs":   321.6,
		"status":       "failed",
		"persisted":    true,
		"requestId":    "req-new",
		"voice":        false,
		"model":        map[string]any{"mode": "openai", "name": "model-new", "hasApiKey": true},
		"memory": map[string]any{
			"recall": map[string]any{
				"status": "failed", "durationMs": 5, "returnedChars": 0,
				"httpStatus": 503, "error": "offline",
			},
			"injection": map[string]any{
				"injectedChars": 0, "injectedTokens": 0, "budgetTokens": 2000,
				"clippedByClient": false,
			},
		},
		"upstream": map[string]any{
			"attempts": []any{
				map[string]any{
					"attempt": 1, "status": 200, "ok": true, "reasoningEffort": "low",
					"durationMs": 50, "mediaType": "text/event-stream",
				},
				map[string]any{
					"attempt": 2, "reasoningEffort": nil, "durationMs": 37.5,
					"error": map[string]any{"name": "ModelResponseError", "message": "HTTP 503"},
				},
			},
		},
		"request": map[string]any{
			"messages": []any{
				map[string]any{"role": "user", "content": "new-user-message"},
			},
		},
		"output": map[string]any{"firstTokenDurationMs": nil, "assistantMessageIds": []any{}},
		"error": map[string]any{
			"name": "ModelResponseError", "message": "failed message",
			"bodyExcerpt": "upstream [REDACTED]", "stack": "stack-line",
			"cause": map[string]any{"message": "root-cause"},
		},
		"memoryWrite": map[string]any{"status": "skipped", "reason": "generation-not-complete"},
	}
}

func TestLoadTurnsSkipsBadLinesAndSorts(t *testing.T) {
	paths := newLogPaths(t.TempDir())
	oldContent := strings.Join([]string{
		`{"type":"turn_started","generationId":"gen-old","ts":"2026-12-24T10:00:00.000Z"}`,
		`{not json`,
		`{"type":"turn_snapshot","generationId":"gen-old","ts":"2026-12-24T10:00:00.000Z","completedAt":"2026-12-24T10:00:00.000Z","status":"complete"}`,
		`null`,
		`[]`,
		`{"type":"turn_snapshot",`,
	}, "\n") + "\n"
	writeRawLog(t, filepath.Join(paths.turnsRoot, "2026-12-24", "gen-old.jsonl"), oldContent)
	writeJSONLines(t, filepath.Join(paths.turnsRoot, "2026-12-25", "gen-new.jsonl"),
		map[string]any{"type": "turn_started", "generationId": "gen-new"},
		map[string]any{"type": "turn_snapshot", "generationId": "gen-new", "ts": "2026-12-25T10:00:00.000Z", "completedAt": "2026-12-25T10:00:00.000Z", "status": "complete"},
	)
	writeJSONLines(t, filepath.Join(paths.turnsRoot, "2026-12-25", "orphan.jsonl"),
		map[string]any{"type": "turn_started", "generationId": "orphan"},
	)

	turns, err := loadTurns(paths.turnsRoot)
	if err != nil {
		t.Fatalf("loadTurns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2", len(turns))
	}
	if turns[0].snapshot["generationId"] != "gen-new" || turns[1].snapshot["generationId"] != "gen-old" {
		t.Fatalf("turn sort order = %v, %v", turns[0].snapshot["generationId"], turns[1].snapshot["generationId"])
	}
	if len(turns[1].events) != 2 {
		t.Fatalf("bad JSONL lines were not skipped: %d events", len(turns[1].events))
	}
}

func TestCLILatestValidatesSnapshotGenerationID(t *testing.T) {
	cases := []struct {
		name       string
		includeID  bool
		generation any
	}{
		{name: "invalid characters", includeID: true, generation: "../bad"},
		{name: "too long", includeID: true, generation: strings.Repeat("a", 129)},
		{name: "missing", includeID: false},
		{name: "not a string", includeID: true, generation: 123},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			paths := newLogPaths(dataDir)
			snapshot := map[string]any{
				"type":        "turn_snapshot",
				"sessionId":   "session-bad",
				"completedAt": "2026-12-26T10:00:00.000Z",
				"status":      "complete",
				"persisted":   true,
			}
			if tc.includeID {
				snapshot["generationId"] = tc.generation
			}
			writeJSONLines(t, filepath.Join(paths.turnsRoot, "2026-12-26", "bad.jsonl"), snapshot)
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			code := run([]string{"latest"}, &stdout, &stderr, envForDataDir(dataDir))
			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "诊断日志查看失败：生成 ID 格式不正确") {
				t.Fatalf("latest invalid snapshot code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCLIListShowAndLatest(t *testing.T) {
	dataDir := t.TempDir()
	paths := newLogPaths(dataDir)
	oldFile := filepath.Join(paths.turnsRoot, "2026-12-24", "gen-old.jsonl")
	writeJSONLines(t, oldFile,
		completeSnapshot("gen-old"),
		map[string]any{"type": "memory_write", "generationId": "gen-old", "ok": true, "status": "stored"},
		map[string]any{"type": "compaction", "generationId": "gen-old", "phase": "finished", "changed": false},
	)
	newFile := filepath.Join(paths.turnsRoot, "2026-12-25", "gen-new.jsonl")
	writeJSONLines(t, newFile, failedSnapshot("gen-new"))
	env := envForDataDir(dataDir)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := run([]string{"list", "--limit", "1"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("list code=%d stderr=%q", code, stderr.String())
	}
	listOut := stdout.String()
	if !strings.Contains(listOut, "最近 1 / 2 轮诊断") || !strings.Contains(listOut, "生成=gen-new") || strings.Contains(listOut, "生成=gen-old") {
		t.Fatalf("unexpected list output:\n%s", listOut)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"latest", "--full"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("latest code=%d stderr=%q", code, stderr.String())
	}
	latestOut := stdout.String()
	for _, expected := range []string{
		"=== 第 gen-new 轮 ===",
		"（本轮未走到上下文构建阶段）",
		"\n[0] user\nnew-user-message\n",
		"错误        ModelResponseError: failed message",
		"上游响应摘要:\nupstream [REDACTED]",
		"调用栈:\nstack-line",
		"底层原因    {\"message\":\"root-cause\"}",
	} {
		if !strings.Contains(latestOut, expected) {
			t.Fatalf("latest output missing %q:\n%s", expected, latestOut)
		}
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"show", "gen-old", "--full"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("show code=%d stderr=%q", code, stderr.String())
	}
	showOut := stdout.String()
	for _, expected := range []string{
		"=== 第 gen-old 轮 ===",
		"回复已写入原话库",
		"recalled-block",
		"摘要边界    7",
		"reasoning=low",
		"\n[1] user\nhello-old\n",
		"\"status\":\"stored\"",
		"\"phase\":\"finished\"",
	} {
		if !strings.Contains(showOut, expected) {
			t.Fatalf("show output missing %q:\n%s", expected, showOut)
		}
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"show", "gen-old", "--json"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("show --json code=%d stderr=%q", code, stderr.String())
	}
	var events []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &events); err != nil {
		t.Fatalf("show --json is not a JSON array: %v\n%s", err, stdout.String())
	}
	if len(events) != 3 || events[0]["generationId"] != "gen-old" {
		t.Fatalf("show --json events = %#v", events)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"show", "missing"}, &stdout, &stderr, env)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "未找到这轮的诊断记录：missing") {
		t.Fatalf("missing show code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"show", "../bad"}, &stdout, &stderr, env)
	if code != 1 || !strings.Contains(stderr.String(), "诊断日志查看失败：生成 ID 格式不正确") {
		t.Fatalf("bad id code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"show"}, &stdout, &stderr, env)
	if code != 1 || !strings.Contains(stderr.String(), "诊断日志查看失败：缺少 generationId") {
		t.Fatalf("missing id code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"unknown"}, &stdout, &stderr, env)
	if code != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "XDer 本地诊断日志查看器（只读）") {
		t.Fatalf("unknown command code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--help"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "用法:") {
		t.Fatalf("--help code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"list"}, &stdout, &stderr, envForDataDir("relative/path"))
	if code != 1 || !strings.Contains(stderr.String(), "诊断日志查看失败：XDER_DATA_DIR 必须是绝对路径") {
		t.Fatalf("relative data dir code=%d stderr=%q", code, stderr.String())
	}
}

func TestCLIRuntimeFiltersAndJSON(t *testing.T) {
	dataDir := t.TempDir()
	paths := newLogPaths(dataDir)
	env := envForDataDir(dataDir)
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	code := run([]string{"runtime"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "暂无运行日志。目录：") {
		t.Fatalf("missing runtime code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	runtimeText := strings.Join([]string{
		`{"v":1,"ts":"2026-12-24T10:00:00.000Z","level":"info","event":"one","text":"hello"}`,
		`{"v":1,"ts":"2026-12-24T10:01:00.000Z","level":"warn","event":"two","text":"needle here"}`,
		`not-json`,
		`{"v":1,"ts":"2026-12-24T10:02:00.000Z","level":"error","event":"three","text":"needle error"}`,
		`null`,
	}, "\n") + "\n"
	writeRawLog(t, filepath.Join(paths.runtimeRoot, "2026-12-24.jsonl"), runtimeText)

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"runtime", "--level", "WARN", "--grep", "NEEDLE"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("runtime filter code=%d stderr=%q", code, stderr.String())
	}
	filtered := stdout.String()
	if !strings.Contains(filtered, "最近 1 条运行日志") || !strings.Contains(filtered, "[WARN]") || !strings.Contains(filtered, "two") || strings.Contains(filtered, "three") || strings.Contains(filtered, "one") {
		t.Fatalf("unexpected filtered runtime output:\n%s", filtered)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"runtime", "--json", "--limit=2"}, &stdout, &stderr, env)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("runtime --json code=%d stderr=%q", code, stderr.String())
	}
	var records []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &records); err != nil {
		t.Fatalf("runtime --json is not a JSON array: %v\n%s", err, stdout.String())
	}
	if len(records) != 2 || records[0]["event"] != "two" || records[1]["event"] != "three" {
		t.Fatalf("runtime --json records = %#v", records)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"runtime", "--limit", "0"}, &stdout, &stderr, env)
	if code != 1 || !strings.Contains(stderr.String(), "诊断日志查看失败：--limit 必须是正整数") {
		t.Fatalf("invalid limit code=%d stderr=%q", code, stderr.String())
	}
}

func TestParseOptionsSupportsInlineValues(t *testing.T) {
	parsed, err := parseOptions([]string{"gen-1", "--full", "--limit=5", "--grep", "needle", "--level=ERROR"})
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	if len(parsed.positional) != 1 || parsed.positional[0] != "gen-1" {
		t.Fatalf("positional = %#v", parsed.positional)
	}
	if !parsed.flags["full"] {
		t.Fatalf("full flag missing")
	}
	if parsed.values["limit"] != "5" || parsed.values["grep"] != "needle" || parsed.values["level"] != "ERROR" {
		t.Fatalf("values = %#v", parsed.values)
	}
	if limit, err := numOption(parsed, "limit", 10); err != nil || limit != 5 {
		t.Fatalf("valid limit = %d, %v", limit, err)
	}

	if _, err := parseOptions([]string{"--limit"}); err == nil || !strings.Contains(err.Error(), "选项 --limit 缺少值") {
		t.Fatalf("missing value error = %v", err)
	}
	if _, err := parseOptions([]string{"--limit", "--full"}); err == nil {
		t.Fatalf("flag-like option value must be rejected")
	}
	for _, raw := range []string{"0", "-1", "10001", "abc", "1.5"} {
		if _, err := numOption(options{values: map[string]string{"limit": raw}}, "limit", 10); err == nil {
			t.Fatalf("limit %q must be rejected", raw)
		}
	}
	if limit, err := numOption(options{values: map[string]string{}}, "limit", 10); err != nil || limit != 10 {
		t.Fatalf("default limit = %d, %v", limit, err)
	}
}

func TestResolveDataDirPlatformDefaults(t *testing.T) {
	base := t.TempDir()
	home := func() (string, error) { return base, nil }
	lookup := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			value, ok := values[name]
			return value, ok
		}
	}
	cases := []struct {
		name string
		env  envSource
		want string
	}{
		{
			name: "windows localappdata",
			env:  envSource{goos: "windows", lookupEnv: lookup(map[string]string{"LOCALAPPDATA": base}), home: home},
			want: filepath.Join(base, "XDerChatBot"),
		},
		{
			name: "windows home fallback",
			env:  envSource{goos: "windows", lookupEnv: lookup(map[string]string{}), home: home},
			want: filepath.Join(base, "AppData", "Local", "XDerChatBot"),
		},
		{
			name: "linux xdg",
			env:  envSource{goos: "linux", lookupEnv: lookup(map[string]string{"XDG_DATA_HOME": base}), home: home},
			want: filepath.Join(base, "xder-chat-bot"),
		},
		{
			name: "darwin home",
			env:  envSource{goos: "darwin", lookupEnv: lookup(map[string]string{}), home: home},
			want: filepath.Join(base, "Library", "Application Support", "XDerChatBot"),
		},
	}
	for _, tc := range cases {
		got, err := resolveDataDir(tc.env)
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	if _, err := resolveDataDir(envForDataDir("relative/path")); err == nil || err.Error() != "XDER_DATA_DIR 必须是绝对路径" {
		t.Fatalf("relative XDER_DATA_DIR error = %v", err)
	}
}
