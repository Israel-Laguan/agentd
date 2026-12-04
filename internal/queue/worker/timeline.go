package worker

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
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
	// scrubSlack is the text a run keeps past the cap, so a secret that straddles the cut is redacted whole before it.
	scrubSlack = 256
)

// TimelineEvent is the payload of a TIMELINE event: one row of an attempt's
// ordered timeline, whichever agent ran it. The row's time is the event's
// created_at.
type TimelineEvent struct {
	Kind          string `json:"kind"`
	Attempt       int    `json:"attempt"`
	Agent         string `json:"agent"`
	Seq           int    `json:"seq"`
	Summary       string `json:"summary"`
	CorrelationID string `json:"correlation_id,omitempty"`
}

// timelineRecorder writes one attempt's timeline. It numbers its own rows, so
// seq is strictly increasing per task however many workers run. A run of
// consecutive thought or message chunks is one row holding the head of the run
// (at most maxTimelineSummary characters), written when another kind arrives.
type timelineRecorder struct {
	sink      models.EventSink
	scrub     sandbox.Scrubber
	taskID    string
	projectID string
	attempt   int
	agent     string
	mu        sync.Mutex
	seq       int
	capped    bool
	pending   struct{ kind, text string }
}

// timelineFor returns the recorder of task's current attempt, creating it on first use and
// resuming its seq from the stored rows, so a restart does not restart the numbering.
// A non-empty agent names the routed agent for later rows.
// shortcut: one recorder per task stays after its last attempt (a few hundred bytes); evict when attempts end if a long-lived daemon shows it.
func (w *Worker) timelineFor(ctx context.Context, task models.Task, agent string) *timelineRecorder {
	key := fmt.Sprintf("%s#%d", task.ID, task.RetryCount)
	v, ok := w.timelines.Load(key)
	if !ok {
		r := &timelineRecorder{sink: w.sink, scrub: w.sandboxScrubber, taskID: task.ID, projectID: task.ProjectID, attempt: task.RetryCount, agent: cmp.Or(agent, "agentd")}
		r.resume(ctx, w.store)
		if v, ok = w.timelines.LoadOrStore(key, r); !ok {
			w.timelines.Delete(fmt.Sprintf("%s#%d", task.ID, task.RetryCount-1))
		}
	}
	r := v.(*timelineRecorder)
	if agent != "" {
		r.mu.Lock()
		r.agent = agent
		r.mu.Unlock()
	}
	return r
}

// resume continues the numbering after the attempt's stored rows.
func (r *timelineRecorder) resume(ctx context.Context, store models.KanbanStore) {
	lister, ok := store.(models.TimelineLister)
	if !ok {
		return
	}
	rows, err := lister.ListTimelineByTask(ctx, r.taskID)
	if err != nil {
		slog.Warn("timeline: resume numbering failed", "task_id", r.taskID, "error", err)
		return
	}
	for _, ev := range rows {
		var e TimelineEvent
		if err := json.Unmarshal([]byte(ev.Payload), &e); err != nil {
			slog.Warn("timeline: skipping an unreadable stored row", "task_id", r.taskID, "event_id", ev.ID, "error", err)
			continue
		}
		if e.Attempt == r.attempt {
			r.seq = max(r.seq, e.Seq)
		}
	}
	r.capped = r.seq > maxTimelineRows
}

// Add records one row: an agentd decision (routing, a permission verdict, a golden
// check, a retry, a handoff) or a tool call. correlation pairs rows of one call.
func (r *timelineRecorder) Add(kind, correlation, summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flush()
	r.write(kind, correlation, summary)
}

// Flush writes the pending run, if any.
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
		r.Add("tool_call", string(c.ToolCallId), fmt.Sprintf("%s [%s] %s %s", c.Title, c.Kind, c.Status, marshal(c.RawInput)))
	case u.ToolCallUpdate != nil:
		c := u.ToolCallUpdate
		status := ""
		if c.Status != nil {
			status = string(*c.Status)
		}
		r.Add("tool_update", string(c.ToolCallId), fmt.Sprintf("%s %s", status, marshal(c.RawOutput)))
	case u.Plan != nil:
		r.Add("plan", "", marshal(u.Plan.Entries))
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
		r.Add("permission", p.ToolCallID, summary)
		return v, nil
	}
}

// chunk keeps the head of a run: text past the cap (and the scrubber's slack) is dropped.
func (r *timelineRecorder) chunk(kind, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending.kind != kind {
		r.flush()
		r.pending.kind = kind
	}
	if room := maxTimelineSummary + scrubSlack - len(r.pending.text); room > 0 {
		r.pending.text += strings.ToValidUTF8(text[:min(len(text), room)], "")
	}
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
	payload, _ := json.Marshal(TimelineEvent{Kind: kind, Attempt: r.attempt, Agent: r.agent, Seq: r.seq, Summary: r.clip(summary), CorrelationID: correlation})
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
	// A recorder outlives the call that made it, so it never holds that call's context.
	err := r.sink.Emit(context.Background(), models.Event{ProjectID: r.projectID, TaskID: sql.NullString{String: r.taskID, Valid: true}, Type: t, Payload: payload})
	if err != nil {
		slog.Error("timeline: failed to append event", "task_id", r.taskID, "type", t, "error", err)
	}
}

func marshal(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}
