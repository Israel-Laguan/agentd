package worker

import (
	"agentd/internal/queue/runaudit"
)

func (w *Worker) RecordTurnSnapshot(
	sessionID, projectID, provider, turnID string,
	messageCount, tokenCount int,
	activeTools []string,
	goalProgress float64,
) {
	if w.auditLogger == nil || !w.auditLogger.Enabled() {
		return
	}
	w.auditLogger.RecordTurnSnapshot(runaudit.TurnSnapshotRecord{
		TaskID:       sessionID,
		ProjectID:    projectID,
		Provider:     provider,
		TokenUsage:   tokenCount,
		SessionID:    sessionID,
		TurnID:       turnID,
		MessageCount: messageCount,
		TokenCount:   tokenCount,
		ActiveTools:  append([]string(nil), activeTools...),
		GoalProgress: goalProgress,
	})
}
