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
	owner     *byte // the dispatch that made it; see timelineOwnerKey
	mu        sync.Mutex
	seq       int
	capped    bool
	pending   struct{ kind, text string }
}

// timelineOwnerKey marks a ctx as one dispatch's (a *byte), so endTimeline
// frees only the recorder that dispatch made: a golden-check retry keeps the
// retry count, and the old dispatch's late cleanup must not free the next one's.
type timelineOwnerKey struct{}

// timelineFor returns the recorder of task's current attempt, creating it on first use and
// resuming its seq from the stored rows, so a restart does not restart the numbering.
// A non-empty agent names the routed agent for later rows. endTimeline frees it
// when the attempt ends.
func (w *Worker) timelineFor(ctx context.Context, task models.Task, agent string) *timelineRecorder {
	key := fmt.Sprintf("%s#%d", task.ID, task.RetryCount)
	v, ok := w.timelines.Load(key)
	if !ok {
		owner, _ := ctx.Value(timelineOwnerKey{}).(*byte)
		r := &timelineRecorder{sink: w.sink, scrub: w.sandboxScrubber, taskID: task.ID, projectID: task.ProjectID, attempt: task.RetryCount, agent: cmp.Or(agent, "agentd"), owner: owner}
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

// endTimeline flushes and frees the attempt's recorder (T-087) when ctx's
// dispatch made it. A later write for the same attempt makes a new one that
// resumes from the stored rows.
func (w *Worker) endTimeline(ctx context.Context, task models.Task) {
	key := fmt.Sprintf("%s#%d", task.ID, task.RetryCount)
	owner, _ := ctx.Value(timelineOwnerKey{}).(*byte)
	v, ok := w.timelines.Load(key)
	if !ok || v.(*timelineRecorder).owner != owner {
		return
	}
	if w.timelines.CompareAndDelete(key, v) {
		v.(*timelineRecorder).Flush()
	}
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

// Permit records each verdict the next permitter gives. The driver's own
// refusals never reach next; they come through Verdict as the request's
// OnRefusal (T-087), so each verdict is recorded once.
func (r *timelineRecorder) Permit(next acp.Permitter) acp.Permitter {
	return func(ctx context.Context, p acp.Permission) (acp.Verdict, error) {
		v, err := next(ctx, p)
		if err != nil {
			return v, err
		}
		r.Verdict(p, v)
		return v, nil
	}
}

// Verdict writes one permission row; a refusal also writes an
// ACP_PERMISSION_DENIED event, the audit record.
func (r *timelineRecorder) Verdict(p acp.Permission, v acp.Verdict) {
	tool := cmp.Or(p.Tool, p.Kind)
	summary := fmt.Sprintf("%s allowed", tool)
	if !v.Allow {
		summary = fmt.Sprintf("%s denied: %s", tool, v.Reason)
		if v.Suspend {
			summary = fmt.Sprintf("%s suspended: %s", tool, v.Reason)
		}
		r.emit(models.EventTypeACPPermissionDenied, r.clip(summary))
	}
	r.Add("permission", p.ToolCallID, summary)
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
