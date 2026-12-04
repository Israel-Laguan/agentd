package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"

	"agentd/internal/agent/acp"
	"agentd/internal/models"
	"agentd/internal/sandbox"

	acpsdk "github.com/coder/acp-go-sdk"
)

const (
	// maxTimelineSummary caps one row's summary; a longer thought is cut, never stored in full.
	maxTimelineSummary = 500
	// maxTimelineRows caps one attempt's rows, then one "truncated" row ends it.
	maxTimelineRows = 500
)

// TimelineEvent is the payload of a TIMELINE event: one row of an attempt's
// ordered timeline, whichever agent ran it. The row's time is the event's
// created_at.
type TimelineEvent struct {
	Kind          string  `json:"kind"`
	Attempt       int     `json:"attempt"`
	Agent         string  `json:"agent"`
	Seq           int     `json:"seq"`
	Summary       string  `json:"summary"`
	CorrelationID string  `json:"correlation_id,omitempty"`
	Tokens        int     `json:"tokens,omitempty"`
	Cost          float64 `json:"cost,omitempty"`
}

// timelineRecorder writes one attempt's timeline. It numbers its own rows, so
// seq is strictly increasing per task however many workers run. Consecutive
// thought or message chunks coalesce into one row, flushed when the text
// reaches maxTimelineSummary or another kind arrives.
type timelineRecorder struct {
	ctx     context.Context
	sink    models.EventSink
	scrub   sandbox.Scrubber
	task    models.Task
	agent   string
	mu      sync.Mutex
	seq     int
	capped  bool
	pending struct{ kind, text string }
}

// timelineFor returns the recorder of task's current attempt, creating it on first use. A non-empty agent names the routed agent for later rows.
func (w *Worker) timelineFor(ctx context.Context, task models.Task, agent string) *timelineRecorder {
	key := fmt.Sprintf("%s#%d", task.ID, task.RetryCount)
	v, _ := w.timelines.LoadOrStore(key, newTimelineRecorder(context.WithoutCancel(ctx), w.sink, w.sandboxScrubber, task, agent))
	r := v.(*timelineRecorder)
	if agent != "" {
		r.mu.Lock()
		r.agent = agent
		r.mu.Unlock()
	}
	return r
}

func newTimelineRecorder(ctx context.Context, sink models.EventSink, scrub sandbox.Scrubber, task models.Task, agent string) *timelineRecorder {
	return &timelineRecorder{ctx: ctx, sink: sink, scrub: scrub, task: task, agent: agent}
}

// Add records one agentd decision (routing, a permission verdict, a golden check, a retry, a handoff).
func (r *timelineRecorder) Add(kind, summary string) { r.add(kind, "", summary) }

// Flush writes the coalesced chunk, if any.
func (r *timelineRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flush()
}

// OnUpdate maps one ACP session/update to timeline rows.
func (r *timelineRecorder) OnUpdate(u acpsdk.SessionUpdate) {
	switch {
	case u.AgentThoughtChunk != nil && u.AgentThoughtChunk.Content.Text != nil:
		r.chunk("thought", u.AgentThoughtChunk.Content.Text.Text)
	case u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil:
		r.chunk("message", u.AgentMessageChunk.Content.Text.Text)
	case u.ToolCall != nil:
		c := u.ToolCall
		r.add("tool_call", string(c.ToolCallId), fmt.Sprintf("%s [%s] %s %s", c.Title, c.Kind, c.Status, marshal(c.RawInput)))
	case u.ToolCallUpdate != nil:
		c := u.ToolCallUpdate
		status := ""
		if c.Status != nil {
			status = string(*c.Status)
		}
		r.add("tool_update", string(c.ToolCallId), fmt.Sprintf("%s %s", status, marshal(c.RawOutput)))
	case u.Plan != nil:
		r.add("plan", "", marshal(u.Plan.Entries))
	}
}

// Permit records each verdict the next permitter gives; a refusal also writes an ACP_PERMISSION_DENIED event, the audit record.
// shortcut: the driver's own refusals (read-only, package installs, unknown calls) never reach next, so they leave no row; add them if audits need them.
func (r *timelineRecorder) Permit(next acp.Permitter) acp.Permitter {
	return func(ctx context.Context, p acp.Permission) (acp.Verdict, error) {
		v, err := next(ctx, p)
		if err != nil {
			return v, err
		}
		summary := fmt.Sprintf("%s allowed", p.Tool)
		if !v.Allow {
			summary = fmt.Sprintf("%s denied: %s", p.Tool, v.Reason)
			if v.Suspend {
				summary = fmt.Sprintf("%s suspended: %s", p.Tool, v.Reason)
			}
			r.emit(models.EventTypeACPPermissionDenied, r.clip(summary))
		}
		r.add("permission", p.ToolCallID, summary)
		return v, nil
	}
}

func (r *timelineRecorder) chunk(kind, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending.kind != kind {
		r.flush()
		r.pending.kind = kind
	}
	r.pending.text += text
	if len(r.pending.text) >= maxTimelineSummary {
		r.flush()
	}
}

func (r *timelineRecorder) add(kind, correlation, summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flush()
	r.write(kind, correlation, summary)
}

// flush and write need r.mu.
func (r *timelineRecorder) flush() {
	if r.pending.text == "" {
		return
	}
	kind, text := r.pending.kind, r.pending.text
	r.pending.kind, r.pending.text = "", ""
	r.write(kind, "", text)
}

func (r *timelineRecorder) write(kind, correlation, summary string) {
	if r.capped {
		return
	}
	if r.seq >= maxTimelineRows {
		r.capped = true
		kind, correlation, summary = "truncated", "", fmt.Sprintf("timeline capped at %d rows", maxTimelineRows)
	}
	r.seq++
	payload, _ := json.Marshal(TimelineEvent{Kind: kind, Attempt: r.task.RetryCount, Agent: r.agent, Seq: r.seq, Summary: r.clip(summary), CorrelationID: correlation})
	r.emit(models.EventTypeTimeline, string(payload))
}

// clip redacts, then caps, so a secret cut by the cap cannot survive it.
func (r *timelineRecorder) clip(s string) string {
	if r.scrub != nil {
		s = r.scrub.Scrub(s)
	}
	return truncateToMax(s, maxTimelineSummary)
}

func (r *timelineRecorder) emit(t models.EventType, payload string) {
	if r.sink == nil {
		return
	}
	_ = r.sink.Emit(r.ctx, models.Event{ProjectID: r.task.ProjectID, TaskID: sql.NullString{String: r.task.ID, Valid: true}, Type: t, Payload: payload})
}

func marshal(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}
