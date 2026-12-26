package chat

import (
	"xder-chat-bot/server/internal/contextwin"
	"xder-chat-bot/server/internal/diagnostics"
	"xder-chat-bot/server/internal/domain"
)

// cloneFields returns a shallow copy so a diagnostics writer cannot mutate a
// map that is shared with another log record.
func cloneFields(fields diagnostics.Fields) diagnostics.Fields {
	clone := make(diagnostics.Fields, len(fields))
	for key, value := range fields {
		clone[key] = value
	}
	return clone
}

// safeAppend writes one turn-journal record. Diagnostics must never influence
// a generation: a nil journal and even a panic are ignored.
func safeAppend(trace *diagnostics.TurnJournal, kind string, fields diagnostics.Fields) {
	if trace == nil {
		return
	}
	defer func() { _ = recover() }()
	trace.Append(kind, cloneFields(fields))
}

func (g *Generations) logInfo(event string, fields diagnostics.Fields) {
	if g == nil || g.diagnostics == nil {
		return
	}
	defer func() { _ = recover() }()
	g.diagnostics.Info(event, fields)
}

func (g *Generations) logWarn(event string, fields diagnostics.Fields) {
	if g == nil || g.diagnostics == nil {
		return
	}
	defer func() { _ = recover() }()
	g.diagnostics.Warn(event, fields)
}

func (g *Generations) logError(event string, fields diagnostics.Fields) {
	if g == nil || g.diagnostics == nil {
		return
	}
	defer func() { _ = recover() }()
	g.diagnostics.Error(event, fields)
}

// nullableString maps an absent TS string to a JSON null instead of "".
func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableStringPointer(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// injectedTokens counts the tokens of a memory block that was actually sent;
// an empty block contributes nothing.
func injectedTokens(block string) int {
	if block == "" {
		return 0
	}
	return contextwin.EstimateTokens(block)
}

// budgetFields renders contextwin.Budget with the JSON key names used by the
// TypeScript ContextBudget, independently of the rule package's struct tags.
func budgetFields(budget contextwin.Budget) diagnostics.Fields {
	return diagnostics.Fields{
		"windowTokens":         budget.WindowTokens,
		"outputReserveTokens":  budget.OutputReserveTokens,
		"inputHardLimitTokens": budget.InputHardLimitTokens,
		"triggerTokens":        budget.TriggerTokens,
		"targetTokens":         budget.TargetTokens,
		"recentRawTokens":      budget.RecentRawTokens,
		"summaryTokens":        budget.SummaryTokens,
		"memoryRecallTokens":   budget.MemoryRecallTokens,
		"chunkTokens":          budget.ChunkTokens,
	}
}

// attemptBaseFields mirrors the serialized ModelAttemptObservation of
// src/model.ts. Keys whose TS value is undefined are omitted; reasoningEffort
// is always present and null when the reasoning field was not sent.
func attemptBaseFields(event domain.ModelAttemptObservation) diagnostics.Fields {
	fields := diagnostics.Fields{
		"kind":            event.Kind,
		"attempt":         event.Attempt,
		"reasoningEffort": nullableStringPointer(event.ReasoningEffort),
		"durationMs":      event.DurationMs,
	}
	if event.Status != nil {
		fields["status"] = *event.Status
	}
	if event.OK != nil {
		fields["ok"] = *event.OK
	}
	if event.MediaType != nil {
		fields["mediaType"] = *event.MediaType
	} else if event.Status != nil {
		// A response arrived without a Content-Type header: the TS observation
		// keeps the key with null rather than dropping it.
		fields["mediaType"] = nil
	}
	if event.HasBody != nil {
		fields["hasBody"] = *event.HasBody
	}
	if event.Error != nil {
		fields["error"] = event.Error
	}
	return fields
}

// attemptObservationFields is the runtime-log flavor of an upstream attempt.
func attemptObservationFields(event domain.ModelAttemptObservation, generationID, sessionID string) diagnostics.Fields {
	fields := attemptBaseFields(event)
	fields["generationId"] = generationID
	fields["sessionId"] = sessionID
	return fields
}

// attemptSnapshot is the turn-snapshot flavor of an upstream attempt.
func attemptSnapshot(event domain.ModelAttemptObservation) diagnostics.Fields {
	return attemptBaseFields(event)
}

// compactionEventFields mirrors observeCompaction in src/generations.ts: the
// event type becomes "phase" and each phase carries exactly the fields of its
// TypeScript counterpart (nullable values stay present as null).
func compactionEventFields(event domain.ContextCompactionEvent) diagnostics.Fields {
	fields := diagnostics.Fields{
		"phase":        event.Type,
		"sessionId":    event.SessionID,
		"generationId": event.GenerationID,
	}
	switch event.Type {
	case "started":
		fields["modelName"] = event.ModelName
	case "finished":
		fields["changed"] = event.Changed
		fields["reason"] = event.Reason
		fields["passes"] = event.Passes
		fields["durationMs"] = event.DurationMs
		fields["boundary"] = nullableInt(event.Boundary)
		fields["summaryTokens"] = nullableInt(event.SummaryTokens)
	case "failed":
		fields["durationMs"] = event.DurationMs
		fields["boundary"] = nullableInt(event.Boundary)
		fields["error"] = event.Error
	}
	return fields
}

// observeCompaction appends a compaction event to the turn journal and writes
// the matching runtime log line. Failed compactions use the error level.
func (g *Generations) observeCompaction(trace *diagnostics.TurnJournal, event domain.ContextCompactionEvent) {
	fields := compactionEventFields(event)
	safeAppend(trace, "compaction", fields)
	if event.Type == "failed" {
		g.logError("context.compact", fields)
	} else {
		g.logInfo("context.compact", fields)
	}
}
