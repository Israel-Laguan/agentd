package worker

import (
	"context"
	"log/slog"
	"strings"
	"time"

	agentacp "agentd/internal/agent/acp"
	"agentd/internal/models"

	acp "github.com/coder/acp-go-sdk"
)

// acpToolCall is one tool call an ACP agent made, as its updates describe it.
type acpToolCall struct {
	id, tool, path string
	status         string // "ok" or "failed"
	resultBytes    int
}

// toolCallRecorder is a store that keeps one row per tool call.
type toolCallRecorder interface {
	InsertToolCall(ctx context.Context, c models.ToolCall) error
}

// finish reports the calls that never ended, as when the agent was stopped.
func (e *acpAttemptEvidence) finish() {
	e.mu.Lock()
	order := e.order
	e.mu.Unlock()
	for _, id := range order {
		e.report(id, true)
	}
}

// report hands the call to onCall once it has ended, or now if the run is over.
func (e *acpAttemptEvidence) report(id acp.ToolCallId, over bool) {
	e.mu.Lock()
	c := e.calls[id]
	ended := over || c.status == acp.ToolCallStatusCompleted || c.status == acp.ToolCallStatusFailed
	if e.onCall == nil || c.reported || !ended {
		e.mu.Unlock()
		return
	}
	c.reported = true
	call := acpToolCall{id: string(id), tool: agentacp.ToolName(c.kind, c.title), status: "ok", resultBytes: c.resultBytes()}
	if c.status != acp.ToolCallStatusCompleted || c.failed() {
		call.status = "failed"
	}
	if call.tool == "read" || call.tool == "write" {
		call.path = strings.Join(e.paths(c), ", ")
	}
	e.mu.Unlock()
	e.onCall(call)
}

// resultBytes is the size of what the call returned, as the agent sent it.
func (c *acpAttemptCall) resultBytes() int {
	if text, ok := c.output.(string); ok {
		return len(text)
	}
	return len(toolOutput(&acp.SessionToolCallUpdate{RawOutput: c.output, Content: c.content}))
}

// recordToolCall stores one row for the tool use report (B-119). It keeps no
// arguments or output, and a row that cannot be stored does not fail the task.
func (w *Worker) recordToolCall(ctx context.Context, task models.Task, c acpToolCall) {
	if w.sandboxScrubber != nil {
		c.tool, c.path = w.sandboxScrubber.Scrub(c.tool), w.sandboxScrubber.Scrub(c.path)
	}
	rec, ok := w.store.(toolCallRecorder)
	if !ok || task.ID == "" {
		return
	}
	row := models.ToolCall{At: time.Now().UTC(), TaskID: task.ID, CallID: c.id, Tool: c.tool, Path: c.path, Status: c.status, ResultBytes: c.resultBytes}
	// A cancelled run's calls count too.
	if err := rec.InsertToolCall(context.WithoutCancel(ctx), row); err != nil {
		slog.Warn("tool call not recorded", "task_id", task.ID, "tool", c.tool, "error", err)
	}
}
