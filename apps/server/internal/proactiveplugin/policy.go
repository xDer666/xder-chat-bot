package proactiveplugin

import (
	"math"
	"strings"
	"time"
)

type gateDecision struct {
	Allowed bool
	Reason  string
}

func clockMinutes(value string) (int, bool) {
	parsed, err := time.Parse("15:04", strings.TrimSpace(value))
	if err != nil {
		return 0, false
	}
	return parsed.Hour()*60 + parsed.Minute(), true
}

func inQuietHours(now time.Time, start, end string) bool {
	if strings.TrimSpace(start) == "" || strings.TrimSpace(end) == "" {
		return false
	}
	startMinute, okStart := clockMinutes(start)
	endMinute, okEnd := clockMinutes(end)
	if !okStart || !okEnd || startMinute == endMinute {
		return false
	}
	current := now.Hour()*60 + now.Minute()
	if startMinute < endMinute {
		return current >= startMinute && current < endMinute
	}
	return current >= startMinute || current < endMinute
}

func unansweredCount(state persistedState, lastUserAt time.Time) int {
	count := 0
	for index := len(state.Sent) - 1; index >= 0; index-- {
		sent := parseStoredTime(state.Sent[index].At)
		if sent.IsZero() {
			continue
		}
		if sent.After(lastUserAt) {
			count++
			continue
		}
		break
	}
	return count
}

func effectiveDriveThreshold(cfg Config, state persistedState) float64 {
	threshold := cfg.DriveThresholdPercent / 100
	boost := 0.1 * float64(min(state.ConsecutiveSilent, 2))
	return math.Min(1, threshold+boost)
}

func driveRatePerHour(cfg Config, unanswered int) float64 {
	damp := 1.0
	switch {
	case unanswered >= 4:
		damp = 0.35
	case unanswered >= 2:
		damp = 0.55
	case unanswered >= 1:
		damp = 0.70
	}
	return cfg.DrivePerHourPercent / 100 * damp
}

func accrueDrive(state *persistedState, cfg Config, now time.Time, unanswered int) {
	last := parseStoredTime(state.LastDriveAt)
	if last.IsZero() {
		last = now
	}
	if now.After(last) {
		hours := now.Sub(last).Hours()
		state.Drive = roundDrive(state.Drive + hours*driveRatePerHour(cfg, unanswered))
	}
	state.LastDriveAt = timeText(now)
}

func failureBackoff(cfg Config, streak int) time.Duration {
	if streak < 1 {
		return 0
	}
	minutes := cfg.SilentCooldownMinutes
	for step := 1; step < streak; step++ {
		minutes *= 2
		if minutes >= 360 {
			return 6 * time.Hour
		}
	}
	return time.Duration(minutes) * time.Minute
}

// speechGateReason limits only outbound speech. Private diary/note actions
// remain available while speech is cooling down or unanswered.
func speechGateReason(cfg Config, state persistedState, now time.Time, lastUserAt, lastTalkAt time.Time) string {
	if !lastTalkAt.IsZero() && now.Sub(lastTalkAt) < time.Duration(cfg.QuietMinutes)*time.Minute {
		return "talked_recently"
	}
	if state.SpokenToday >= cfg.MaxPerDay {
		return "daily_limit"
	}
	unanswered := unansweredCount(state, lastUserAt)
	if unanswered >= cfg.MaxUnanswered {
		return "unanswered_backoff"
	}
	lastSpokeAt := parseStoredTime(state.LastSpokeAt)
	if !lastSpokeAt.IsZero() {
		factor := 1
		for step := 0; step < unanswered && step < 3; step++ {
			factor *= 2
		}
		if now.Sub(lastSpokeAt) < time.Duration(cfg.MinGapMinutes*factor)*time.Minute {
			return "spoke_gap"
		}
	}
	return ""
}

func evaluateWakeGate(cfg Config, state persistedState, now time.Time, lastUserAt, lastTalkAt time.Time) gateDecision {
	local := now.In(cfg.Location)
	if inQuietHours(local, cfg.QuietStart, cfg.QuietEnd) {
		return gateDecision{Reason: "quiet_hours"}
	}
	if lastUserAt.IsZero() {
		return gateDecision{Reason: "no_conversation"}
	}
	if state.QuietToday >= cfg.MaxSilentPerDay {
		return gateDecision{Reason: "non_speech_limit"}
	}
	if !cfg.AllowSelfActions {
		if reason := speechGateReason(cfg, state, now, lastUserAt, lastTalkAt); reason != "" {
			return gateDecision{Reason: reason}
		}
	}
	lastWakeAt := parseStoredTime(state.LastWakeAt)
	if !lastWakeAt.IsZero() {
		switch state.LastWakeKind {
		case "silent":
			if now.Sub(lastWakeAt) < time.Duration(cfg.SilentCooldownMinutes)*time.Minute {
				return gateDecision{Reason: "silent_cooldown"}
			}
		case "action":
			if now.Sub(lastWakeAt) < time.Duration(cfg.ActionCooldownMinutes)*time.Minute {
				return gateDecision{Reason: "action_cooldown"}
			}
		}
	}
	if state.FailureStreak > 0 && !lastWakeAt.IsZero() && now.Sub(lastWakeAt) < failureBackoff(cfg, state.FailureStreak) {
		return gateDecision{Reason: "failure_backoff"}
	}
	if state.Drive+1e-9 < effectiveDriveThreshold(cfg, state) {
		return gateDecision{Reason: "drive_not_ready"}
	}
	return gateDecision{Allowed: true}
}
