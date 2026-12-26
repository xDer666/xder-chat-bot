package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var generationIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

const localTimeLayout = "2006/01/02 15:04:05"

type turnLog struct {
	file     string
	events   []map[string]any
	snapshot map[string]any
}

func lookup(record map[string]any, key string) (any, bool) {
	if record == nil {
		return nil, false
	}
	value, ok := record[key]
	return value, ok
}

func objectValue(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return nil
}

func objectField(record map[string]any, key string) map[string]any {
	value, _ := lookup(record, key)
	return objectValue(value)
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		number, err := typed.Float64()
		return err == nil && number != 0
	case float64:
		return typed != 0
	default:
		return true
	}
}

func asFloat(value any) float64 {
	switch typed := value.(type) {
	case json.Number:
		number, _ := typed.Float64()
		return number
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint64:
		return float64(typed)
	case string:
		number, _ := strconv.ParseFloat(typed, 64)
		return number
	default:
		return 0
	}
}

func scalarText(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'g', -1, 32)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return compactJSON(typed)
	}
}

func displayField(record map[string]any, key string) string {
	if record == nil {
		return "undefined"
	}
	value, ok := record[key]
	if !ok {
		return "undefined"
	}
	return scalarText(value)
}

func nullishField(record map[string]any, key, fallback string) string {
	if record == nil {
		return fallback
	}
	value, ok := record[key]
	if !ok || value == nil {
		return fallback
	}
	return scalarText(value)
}

func nullishZeroText(record map[string]any, key string) string {
	if record == nil {
		return "0"
	}
	value, ok := record[key]
	if !ok || value == nil {
		return "0"
	}
	return scalarText(value)
}

func firstTruthyField(record map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := lookup(record, key); ok && truthy(value) {
			return value
		}
	}
	return nil
}

func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}

func compactJSON(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

func writePrettyJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func decodeJSONLine(line string) (map[string]any, bool) {
	decoder := json.NewDecoder(strings.NewReader(line))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	record, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return record, true
}

func jsonLines(filename string) ([]map[string]any, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	records := make([]map[string]any, 0, len(lines))
	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if record, ok := decodeJSONLine(line); ok {
			records = append(records, record)
		}
	}
	return records, nil
}

func turnFiles(directory string) ([]string, error) {
	if _, err := os.Stat(directory); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	files := make([]string, 0)
	var walk func(string) error
	walk = func(current string) error {
		entries, err := os.ReadDir(current)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(current, entry.Name())
			if entry.IsDir() {
				if err := walk(path); err != nil {
					return err
				}
				continue
			}
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".jsonl") {
				files = append(files, path)
			}
		}
		return nil
	}
	if err := walk(directory); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func turnSortKey(snapshot map[string]any) string {
	return scalarText(firstTruthyField(snapshot, "completedAt", "ts"))
}

func loadTurns(turnsRoot string) ([]turnLog, error) {
	files, err := turnFiles(turnsRoot)
	if err != nil {
		return nil, err
	}
	turns := make([]turnLog, 0)
	for _, file := range files {
		events, err := jsonLines(file)
		if err != nil {
			return nil, err
		}
		var snapshot map[string]any
		for _, event := range events {
			if event["type"] == "turn_snapshot" {
				snapshot = event
				break
			}
		}
		if snapshot == nil {
			continue
		}
		turns = append(turns, turnLog{file: file, events: events, snapshot: snapshot})
	}
	sort.SliceStable(turns, func(i, j int) bool {
		return turnSortKey(turns[i].snapshot) > turnSortKey(turns[j].snapshot)
	})
	return turns, nil
}

func localTime(value any) string {
	switch typed := value.(type) {
	case string:
		if typed == "" {
			return ""
		}
		if parsed, ok := parseTimestamp(typed); ok {
			return parsed.Local().Format(localTimeLayout)
		}
		return typed
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return time.UnixMilli(int64(number)).Local().Format(localTimeLayout)
		}
	case float64:
		return time.UnixMilli(int64(typed)).Local().Format(localTimeLayout)
	case nil:
		return ""
	}
	return scalarText(value)
}

func parseTimestamp(value string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func onceLine(text string) string {
	collapsed := strings.Join(strings.Fields(text), " ")
	runes := []rune(collapsed)
	if len(runes) > 180 {
		return string(runes[:180])
	}
	return collapsed
}

func statusLabel(value any) string {
	if status, ok := value.(string); ok {
		switch status {
		case "complete":
			return "完整"
		case "stopped":
			return "已停止"
		case "failed":
			return "失败"
		default:
			return status
		}
	}
	return scalarText(value)
}

func snapshotGenerationID(snapshot map[string]any) (string, bool) {
	value, ok := lookup(snapshot, "generationId")
	if !ok {
		return "", false
	}
	id, ok := value.(string)
	return id, ok
}

func showByID(paths logPaths, generationID string, parsed options, stdout, stderr io.Writer) (int, error) {
	if !generationIDPattern.MatchString(generationID) {
		return 0, errors.New("生成 ID 格式不正确")
	}
	turns, err := loadTurns(paths.turnsRoot)
	if err != nil {
		return 0, err
	}
	for _, turn := range turns {
		if value, ok := lookup(turn.snapshot, "generationId"); ok {
			if id, ok := value.(string); ok && id == generationID {
				if err := renderShow(turn, parsed, stdout); err != nil {
					return 0, err
				}
				return 0, nil
			}
		}
	}
	_, _ = fmt.Fprintf(stderr, "未找到这轮的诊断记录：%s\n", generationID)
	return 1, nil
}

func listTurns(paths logPaths, parsed options, stdout io.Writer) error {
	limit, err := numOption(parsed, "limit", 10)
	if err != nil {
		return err
	}
	turns, err := loadTurns(paths.turnsRoot)
	if err != nil {
		return err
	}
	if len(turns) == 0 {
		_, _ = fmt.Fprintf(stdout, "暂无每轮诊断记录。目录：%s\n", paths.turnsRoot)
		return nil
	}
	count := limit
	if count > len(turns) {
		count = len(turns)
	}
	_, _ = fmt.Fprintf(stdout, "最近 %d / %d 轮诊断（数据目录：%s）\n", count, len(turns), paths.logsRoot)
	for _, turn := range turns[:count] {
		snapshot := turn.snapshot
		memory := objectField(snapshot, "memory")
		recall := objectField(memory, "recall")
		memoryText := "?"
		if value, ok := lookup(recall, "status"); ok && value != nil {
			memoryText = scalarText(value)
		}
		injection := objectField(memory, "injection")
		injectedValue, hasInjected := lookup(injection, "injectedTokens")
		context := objectField(snapshot, "context")
		contextTokens, hasContextTokens := lookup(context, "estimatedTokensSent")

		parts := make([]string, 0, 8)
		parts = append(parts, localTime(firstTruthyField(snapshot, "completedAt", "ts")))
		parts = append(parts, statusLabel(snapshot["status"]))
		parts = append(parts, fmt.Sprintf("%.0fms", math.Round(asFloat(snapshot["durationMs"]))))
		parts = append(parts, "会话="+firstRunes(nullishField(snapshot, "sessionId", "?"), 8))
		parts = append(parts, "生成="+displayField(snapshot, "generationId"))
		parts = append(parts, "模型="+nullishField(objectField(snapshot, "model"), "name", "?"))
		memoryPart := "记忆=" + memoryText
		if hasInjected {
			memoryPart += "/" + scalarText(injectedValue) + "tok"
		}
		parts = append(parts, memoryPart)
		if hasContextTokens {
			parts = append(parts, "上下文≈"+scalarText(contextTokens)+"tok")
		}
		filtered := make([]string, 0, len(parts))
		for _, part := range parts {
			if part != "" {
				filtered = append(filtered, part)
			}
		}
		_, _ = fmt.Fprintln(stdout, strings.Join(filtered, "  |  "))
	}
	_, _ = fmt.Fprintln(stdout, "查看某一轮：npm run diagnostics -- show <生成ID>；加 --full 可看完整请求。")
	return nil
}

func renderShow(turn turnLog, parsed options, stdout io.Writer) error {
	if parsed.flags["json"] {
		return writePrettyJSON(stdout, turn.events)
	}
	snapshot := turn.snapshot
	if snapshot == nil {
		snapshot = map[string]any{}
	}
	_, _ = fmt.Fprintf(stdout, "=== 第 %s 轮 ===\n", displayField(snapshot, "generationId"))
	_, _ = fmt.Fprintf(stdout, "时间        %s → %s（%sms）\n",
		localTime(snapshot["startedAt"]),
		localTime(snapshot["completedAt"]),
		fmt.Sprintf("%.0f", math.Round(asFloat(snapshot["durationMs"]))),
	)
	persistedText := "回复未成功写入原话库"
	if truthy(snapshot["persisted"]) {
		persistedText = "回复已写入原话库"
	}
	_, _ = fmt.Fprintf(stdout, "状态        %s，%s\n", statusLabel(snapshot["status"]), persistedText)
	_, _ = fmt.Fprintf(stdout, "会话        %s\n", displayField(snapshot, "sessionId"))
	_, _ = fmt.Fprintf(stdout, "请求 ID     %s\n", nullishField(snapshot, "requestId", "（无）"))
	_, _ = fmt.Fprintf(stdout, "模型        %s\n", compactJSON(snapshot["model"]))
	voiceText := "否"
	if truthy(snapshot["voice"]) {
		voiceText = "是"
	}
	_, _ = fmt.Fprintf(stdout, "语音轮次    %s\n", voiceText)

	_, _ = fmt.Fprintln(stdout, "\n--- 记忆召回与注入 ---")
	memory := objectField(snapshot, "memory")
	recall := objectField(memory, "recall")
	_, _ = fmt.Fprintf(stdout, "召回状态    %s，%sms，服务返回 %s 字符\n",
		displayField(recall, "status"),
		nullishZeroText(recall, "durationMs"),
		nullishZeroText(recall, "returnedChars"),
	)
	if value, ok := lookup(recall, "httpStatus"); ok {
		_, _ = fmt.Fprintf(stdout, "HTTP 状态   %s\n", scalarText(value))
	}
	if value, ok := lookup(recall, "serviceTruncation"); ok && truthy(value) {
		truncation := objectValue(value)
		_, _ = fmt.Fprintf(stdout, "服务截断    展示 %s / 命中 %s\n", displayField(truncation, "shown"), displayField(truncation, "matched"))
	}
	if value, ok := lookup(recall, "returnedBlock"); ok && truthy(value) {
		_, _ = fmt.Fprintln(stdout, "服务返回原文（客户端裁剪前）:")
		_, _ = fmt.Fprintln(stdout, scalarText(value))
	}
	if value, ok := lookup(memory, "injection"); ok && truthy(value) {
		injection := objectValue(value)
		injectedLabel := "未注入"
		if asFloat(injection["injectedChars"]) > 0 {
			injectedLabel = "已注入"
		}
		_, _ = fmt.Fprintf(stdout, "注入结果    %s，预算 %s，实际 %s，客户端裁剪=%s\n",
			injectedLabel,
			displayField(injection, "budgetTokens"),
			displayField(injection, "injectedTokens"),
			displayField(injection, "clippedByClient"),
		)
		if block, ok := lookup(injection, "injectedBlock"); ok && truthy(block) {
			_, _ = fmt.Fprintln(stdout, "实际进入模型的记忆块:")
			_, _ = fmt.Fprintln(stdout, scalarText(block))
		}
	}

	_, _ = fmt.Fprintln(stdout, "\n--- 上下文 ---")
	if value, ok := lookup(snapshot, "context"); ok && truthy(value) {
		context := objectValue(value)
		summary := make(map[string]any, 6)
		for _, key := range []string{"windowTokens", "estimatedTokensBeforeFit", "estimatedTokensSent", "inputHardLimitTokens", "droppedByEmergencyFit", "messageCounts"} {
			if field, exists := lookup(context, key); exists {
				summary[key] = field
			}
		}
		_, _ = fmt.Fprintf(stdout, "预算与用量  %s\n", compactJSON(summary))
		_, _ = fmt.Fprintf(stdout, "摘要边界    %s\n", nullishField(context, "summaryBoundary", "未使用摘要"))
		_, _ = fmt.Fprintf(stdout, "使用摘要    %s\n", compactJSON(context["summaryApplied"]))
		_, _ = fmt.Fprintf(stdout, "全部预算    %s\n", compactJSON(context["budget"]))
	} else {
		_, _ = fmt.Fprintln(stdout, "（本轮未走到上下文构建阶段）")
	}

	_, _ = fmt.Fprintln(stdout, "\n--- 上游模型尝试 ---")
	upstream := objectField(snapshot, "upstream")
	attemptsValue, _ := lookup(upstream, "attempts")
	attempts, _ := attemptsValue.([]any)
	if len(attempts) == 0 {
		_, _ = fmt.Fprintln(stdout, "（无 HTTP 尝试记录，可能是模拟模型或尚未调用）")
	}
	for _, rawAttempt := range attempts {
		attempt := objectValue(rawAttempt)
		if attempt == nil {
			continue
		}
		outcome := ""
		if errorValue, ok := lookup(attempt, "error"); ok && truthy(errorValue) {
			errorObject := objectValue(errorValue)
			outcome = displayField(errorObject, "name") + ": " + displayField(errorObject, "message")
		} else {
			outcome = "HTTP " + displayField(attempt, "status") + " ok=" + displayField(attempt, "ok")
		}
		line := "#" + displayField(attempt, "attempt") + " " + outcome + "，reasoning=" + displayField(attempt, "reasoningEffort") + "，" + displayField(attempt, "durationMs") + "ms"
		if mediaType, ok := lookup(attempt, "mediaType"); ok && truthy(mediaType) {
			line += "，type=" + scalarText(mediaType)
		}
		_, _ = fmt.Fprintln(stdout, line)
	}

	_, _ = fmt.Fprintln(stdout, "\n--- 请求与结果 ---")
	request := objectField(snapshot, "request")
	messagesValue, _ := lookup(request, "messages")
	messages, _ := messagesValue.([]any)
	requestLine := fmt.Sprintf("模型请求    %d 条消息", len(messages))
	if len(messages) > 0 {
		requestLine += "（使用 --full 查看完整原文）"
	}
	_, _ = fmt.Fprintln(stdout, requestLine)
	if parsed.flags["full"] {
		for index, rawMessage := range messages {
			message := objectValue(rawMessage)
			_, _ = fmt.Fprintf(stdout, "\n[%d] %s\n%s\n", index, displayField(message, "role"), displayField(message, "content"))
		}
	}
	_, _ = fmt.Fprintf(stdout, "输出        %s\n", compactJSON(snapshot["output"]))
	if errorValue, ok := lookup(snapshot, "error"); ok && truthy(errorValue) {
		errorObject := objectValue(errorValue)
		prefix := ""
		if name := displayField(errorObject, "name"); name != "undefined" && name != "null" && name != "" {
			prefix = name + ": "
		}
		messagePart := scalarText(errorValue)
		if errorObject != nil {
			if message, hasMessage := lookup(errorObject, "message"); hasMessage && message != nil {
				messagePart = scalarText(message)
			}
		}
		_, _ = fmt.Fprintf(stdout, "错误        %s%s\n", prefix, messagePart)
		if errorObject != nil {
			if body, ok := lookup(errorObject, "bodyExcerpt"); ok && truthy(body) {
				_, _ = fmt.Fprintf(stdout, "上游响应摘要:\n%s\n", scalarText(body))
			}
			if stack, ok := lookup(errorObject, "stack"); ok && truthy(stack) {
				_, _ = fmt.Fprintf(stdout, "调用栈:\n%s\n", scalarText(stack))
			}
			if cause, ok := lookup(errorObject, "cause"); ok && truthy(cause) {
				_, _ = fmt.Fprintf(stdout, "底层原因    %s\n", compactJSON(cause))
			}
		}
	} else {
		_, _ = fmt.Fprintln(stdout, "错误        无")
	}

	_, _ = fmt.Fprintln(stdout, "\n--- 记忆写回回执 ---")
	var writeReceipt map[string]any
	for _, event := range turn.events {
		if event["type"] == "memory_write" {
			writeReceipt = event
			break
		}
	}
	if writeReceipt != nil {
		_, _ = fmt.Fprintln(stdout, compactJSON(writeReceipt))
	} else {
		initial := any(map[string]any{})
		if value, ok := lookup(snapshot, "memoryWrite"); ok && value != nil {
			initial = value
		}
		_, _ = fmt.Fprintln(stdout, "初始状态: "+compactJSON(initial))
	}
	_, _ = fmt.Fprintln(stdout, "\n--- 回复后的后台压缩 ---")
	compactions := make([]map[string]any, 0)
	for _, event := range turn.events {
		if event["type"] == "compaction" {
			compactions = append(compactions, event)
		}
	}
	if len(compactions) == 0 {
		_, _ = fmt.Fprintln(stdout, "（没有压缩事件；可能尚未执行）")
	} else {
		for _, event := range compactions {
			_, _ = fmt.Fprintln(stdout, compactJSON(event))
		}
	}
	_, _ = fmt.Fprintf(stdout, "\n原始事件文件: %s\n", turn.file)
	return nil
}

func readRuntime(paths logPaths, parsed options, stdout io.Writer) error {
	limit, err := numOption(parsed, "limit", 40)
	if err != nil {
		return err
	}
	level := strings.ToLower(parsed.values["level"])
	needle := strings.ToLower(parsed.values["grep"])
	if _, err := os.Stat(paths.runtimeRoot); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintf(stdout, "暂无运行日志。目录：%s\n", paths.runtimeRoot)
			return nil
		}
		return err
	}
	entries, err := os.ReadDir(paths.runtimeRoot)
	if err != nil {
		return err
	}
	names := make([]string, 0)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	records := make([]map[string]any, 0)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(paths.runtimeRoot, name))
		if err != nil {
			return err
		}
		for _, rawLine := range strings.Split(string(data), "\n") {
			line := strings.TrimSuffix(rawLine, "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(line), needle) {
				continue
			}
			record, ok := decodeJSONLine(line)
			if !ok {
				continue
			}
			if level != "" {
				recordLevel, ok := record["level"].(string)
				if !ok || recordLevel != level {
					continue
				}
			}
			records = append(records, record)
		}
	}
	if len(records) > limit {
		records = records[len(records)-limit:]
	}
	if parsed.flags["json"] {
		return writePrettyJSON(stdout, records)
	}
	_, _ = fmt.Fprintf(stdout, "最近 %d 条运行日志（%s）\n", len(records), paths.runtimeRoot)
	for _, record := range records {
		details := make(map[string]any, len(record))
		for key, value := range record {
			switch key {
			case "v", "ts", "level", "event":
				continue
			}
			details[key] = value
		}
		_, _ = fmt.Fprintf(stdout, "%s [%s] %s %s\n",
			localTime(record["ts"]),
			strings.ToUpper(displayField(record, "level")),
			displayField(record, "event"),
			onceLine(compactJSON(details)),
		)
	}
	return nil
}
