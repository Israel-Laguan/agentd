package runaudit

import (
	"log/slog"
	"time"
)

// AuditLogger writes structured audit records when enabled.
type AuditLogger struct {
	sink    AuditSink
	enabled bool
}

// NewAuditLogger returns a logger backed by sink. When enabled is false, writes are no-ops.
func NewAuditLogger(sink AuditSink, enabled bool) *AuditLogger {
	return &AuditLogger{sink: sink, enabled: enabled}
}

// Enabled reports whether structured audit logging is active.
func (l *AuditLogger) Enabled() bool {
	return l != nil && l.enabled && l.sink != nil
}

// RecordToolDispatch writes a tool call audit record.
func (l *AuditLogger) RecordToolDispatch(rec AuditRecord) {
	if !l.Enabled() {
		return
	}
	rec.Timestamp = time.Now().UTC()
	if err := l.sink.WriteAudit(rec); err != nil {
		slog.Warn("structured audit write failed",
			"record_type", RecordTypeToolDispatch,
			"task_id", rec.TaskID,
			"tool_name", rec.ToolName,
			"error", err,
		)
	}
}

// RecordTaskEvent writes a task lifecycle event (task_start, task_complete, task_fail, or task_review).
func (l *AuditLogger) RecordTaskEvent(rec TaskAuditRecord) {
	if !l.Enabled() {
		return
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.Type == "" {
		rec.Type = rec.RecordType
	}
	if err := l.sink.WriteTaskEvent(rec); err != nil {
		slog.Warn("structured audit write failed",
			"record_type", rec.RecordType,
			"task_id", rec.TaskID,
			"error", err,
		)
	}
}
