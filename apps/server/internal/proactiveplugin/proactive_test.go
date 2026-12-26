package proactiveplugin

import (
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	cfg, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestQuietHoursWrapMidnight(t *testing.T) {
	if !inQuietHours(time.Date(2026, 12, 25, 23, 45, 0, 0, time.UTC), "23:30", "08:00") {
		t.Fatal("23:45 must be quiet")
	}
	if inQuietHours(time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC), "23:30", "08:00") {
		t.Fatal("08:00 must be allowed")
	}
	if inQuietHours(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC), "23:30", "08:00") {
		t.Fatal("noon must be allowed")
	}
}

func TestDriveAndUnansweredBackoff(t *testing.T) {
	cfg := testConfig(t)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	state := newState()
	state.Seeded = true
	state.Drive = 0.30
	state.LastDriveAt = timeText(now.Add(-6 * time.Hour))
	state.Sent = []SentRecord{{At: timeText(now.Add(-8 * time.Hour))}, {At: timeText(now.Add(-2 * time.Hour))}, {At: timeText(now.Add(-time.Hour))}}
	lastUser := now.Add(-12 * time.Hour)
	unanswered := unansweredCount(state, lastUser)
	if unanswered != 3 {
		t.Fatalf("unanswered = %d", unanswered)
	}
	accrueDrive(&state, cfg, now, unanswered)
	if state.Drive >= cfg.DriveThresholdPercent/100 {
		t.Fatalf("backoff should damp drive, got %f", state.Drive)
	}
	state.Sent = append(state.Sent, SentRecord{At: timeText(now.Add(-30 * time.Minute))})
	unanswered = unansweredCount(state, lastUser)
	if unanswered < cfg.MaxUnanswered {
		t.Fatal("expected unanswered cap")
	}
	state.Drive = 0.80
	cfg.AllowSelfActions = false
	gate := evaluateWakeGate(cfg, state, now, lastUser, now.Add(-7*time.Hour))
	if gate.Allowed || gate.Reason != "unanswered_backoff" {
		t.Fatalf("gate = %+v", gate)
	}
	cfg.AllowSelfActions = true
	gate = evaluateWakeGate(cfg, state, now, lastUser, now.Add(-7*time.Hour))
	if !gate.Allowed {
		t.Fatalf("private actions should remain possible, gate = %+v", gate)
	}
}

func TestSpeechQuotaRemovesSpeakFromPrompt(t *testing.T) {
	cfg := testConfig(t)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	state := newState()
	state.Seeded = true
	state.SpokenToday = cfg.MaxPerDay
	state.LastSpokeAt = timeText(now.Add(-4 * time.Hour))
	detail := &domain.SessionDetail{}
	detail.Messages = []domain.Message{{ID: "u1", Role: "user", Content: "今天好累", Status: domain.MessageStatusComplete, CreatedAt: timeText(now.Add(-7 * time.Hour))}}
	facts := readFacts(detail)
	messages := buildDecisionMessages(cfg, now, facts, state)
	prompt := messages[len(messages)-1].Content
	if strings.Contains(prompt, "- speak：") || !strings.Contains(prompt, "diary|note|silent") {
		t.Fatalf("speak must be unavailable: %s", prompt)
	}
}

func TestParseDecisionRequiresStructuredAction(t *testing.T) {
	decision, err := parseDecision("```json\n{\"decision\":\"speak\",\"text\":\"今天辛苦了\",\"reason\":\"关心\"}\n```")
	if err != nil || decision.Decision != "speak" || decision.Text != "今天辛苦了" {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	decision, err = parseDecision("SKIP")
	if err != nil || decision.Decision != "silent" {
		t.Fatalf("SKIP = %+v %v", decision, err)
	}
	if _, err := parseDecision("我觉得可以聊聊"); err == nil {
		t.Fatal("plain prose must not become an action")
	}
}
