package runaudit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	RecordTypeToolDispatch  = "tool_dispatch"
	RecordTypeTaskStart     = "task_start"
	RecordTypeTaskComplete  = "task_complete"
	RecordTypeTaskFail      = "task_fail"
	RecordTypeTaskReview    = "task_review"
	RecordTypeTaskSuspended = "task_suspended"
	RecordTypeDaemonStart   = "daemon_start"
)

// AuditRecord is a structured audit entry for one tool call of an agent.
// Arguments are hashed rather than stored in full to avoid leaking secrets.
type AuditRecord struct {
	Type         string    `json:"type,omitempty"`
	RecordType   string    `json:"record_type,omitempty"`
	TaskID       string    `json:"task_id"`
	ProjectID    string    `json:"project_id"`
	Provider     string    `json:"provider"`
	Agent        string    `json:"agent"`
	CallID       string    `json:"call_id"`
	ToolName     string    `json:"tool_name"`
	Path         string    `json:"path,omitempty"`
	ArgsHash     string    `json:"args_hash"`
	ResultStatus string    `json:"result_status"`
	ElapsedMs    int64     `json:"elapsed_ms"`
	Timestamp    time.Time `json:"timestamp"`
}

// TaskAuditRecord captures a task lifecycle event (start, complete, fail, or review handoff).
type TaskAuditRecord struct {
	Type       string    `json:"type,omitempty"`
	RecordType string    `json:"record_type,omitempty"`
	TaskID     string    `json:"task_id"`
	ProjectID  string    `json:"project_id"`
	Provider   string    `json:"provider"`
	Command    string    `json:"command,omitempty"`
	ExitCode   int       `json:"exit_code"`
	TokenUsage int       `json:"token_usage"`
	Timestamp  time.Time `json:"timestamp"`
}

// DaemonStartRecord is written to the audit file when the daemon initialises
// so that the presence of the file confirms audit is active.
type DaemonStartRecord struct {
	Type       string    `json:"type,omitempty"`
	RecordType string    `json:"record_type,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// AuditSink persists structured audit records.
type AuditSink interface {
	WriteAudit(AuditRecord) error
	WriteTaskEvent(TaskAuditRecord) error
}

// FileAuditSink appends JSON lines to a file.
type FileAuditSink struct {
	path string
	mu   sync.Mutex
}

// NewFileAuditSink returns a sink that writes to path.
func NewFileAuditSink(path string) *FileAuditSink {
	return &FileAuditSink{path: path}
}

func (s *FileAuditSink) WriteAudit(rec AuditRecord) error {
	rec.RecordType = RecordTypeToolDispatch
	rec.Type = rec.RecordType
	return s.appendJSON(rec)
}

func (s *FileAuditSink) WriteTaskEvent(rec TaskAuditRecord) error {
	if rec.RecordType == "" {
		rec.RecordType = rec.Type
	}
	if rec.Type == "" {
		rec.Type = rec.RecordType
	}
	return s.appendJSON(rec)
}

func (s *FileAuditSink) WriteDaemonStart(rec DaemonStartRecord) error {
	if rec.RecordType == "" {
		rec.RecordType = RecordTypeDaemonStart
	}
	if rec.Type == "" {
		rec.Type = rec.RecordType
	}
	return s.appendJSON(rec)
}

func (s *FileAuditSink) appendJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck

	if _, err := f.Write(data); err != nil {
		return err
	}
	return nil
}

// EnsureAuditFile creates the audit file (and parent directories) and writes a
// daemon_start marker so that the file exists before any task runs. It is safe
// to call multiple times; each call appends one daemon_start record.
func EnsureAuditFile(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	sink := NewFileAuditSink(path)
	rec := DaemonStartRecord{
		Type:       RecordTypeDaemonStart,
		RecordType: RecordTypeDaemonStart,
		Timestamp:  time.Now().UTC(),
	}
	return sink.WriteDaemonStart(rec)
}

func HashArgs(args string) string {
	sum := sha256.Sum256([]byte(args))
	return hex.EncodeToString(sum[:])
}
