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
// seq is strictly increasing per attempt however many workers run. A run of
// consecutive thought or message chunks is one row holding the head of the run
// (at most maxTimelineSummary characters), written when another kind arrives.
type timelineRecorder struct {
	sink      models.EventSink
	scrub     sandbox.Scrubber
	taskID    string
	projectID string
	attempt   int
	agent     string
	owner     *timelineDispatch // the dispatch that made it
	store     models.KanbanStore
	mu        sync.Mutex
	seq       int
	capped    bool
	resumed   bool // the attempt's stored rows were read, so seq continues them
	pending   struct{ kind, text string }
}

// timelineOwnerKey marks a ctx as one dispatch's (*timelineDispatch), so
// endTimeline frees only the recorders that dispatch made: a golden-check retry
// keeps the retry count, and the old dispatch's late cleanup must not free the
// next one's.
type timelineOwnerKey struct{}

// timelineDispatch is the keys of the recorders one dispatch made, including
// one under a retry count its own failure raised.
type timelineDispatch struct {
	mu   sync.Mutex
	keys []string
}

// timelineFor returns the recorder of task's current attempt, creating it on first use and
// resuming its seq from the stored rows, so a restart does not restart the numbering.
// A non-empty agent names the routed agent for later rows. endTimeline frees it
// when the attempt ends.
func (w *Worker) timelineFor(ctx context.Context, task models.Task, agent string) *timelineRecorder {
	key := fmt.Sprintf("%s#%d", task.ID, task.RetryCount)
	v, ok := w.timelines.Load(key)
	if !ok {
		owner, _ := ctx.Value(timelineOwnerKey{}).(*timelineDispatch)
		r := &timelineRecorder{sink: w.sink, scrub: w.sandboxScrubber, store: w.store, taskID: task.ID, projectID: task.ProjectID, attempt: task.RetryCount, agent: cmp.Or(agent, "agentd"), owner: owner}
		r.resume(ctx)
		if v, ok = w.timelines.LoadOrStore(key, r); !ok {
			w.timelines.Delete(fmt.Sprintf("%s#%d", task.ID, task.RetryCount-1))
			if owner != nil {
				owner.mu.Lock()
				owner.keys = append(owner.keys, key)
				owner.mu.Unlock()
			}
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

// endTimeline flushes and frees the recorders ctx's dispatch made (T-087);
// with no dispatch, task's attempt's recorder if no dispatch made it. A later
// write for the same attempt makes a new one that resumes from the stored rows.
func (w *Worker) endTimeline(ctx context.Context, task models.Task) {
	owner, _ := ctx.Value(timelineOwnerKey{}).(*timelineDispatch)
	keys := []string{fmt.Sprintf("%s#%d", task.ID, task.RetryCount)}
	if owner != nil {
		owner.mu.Lock()
		keys, owner.keys = owner.keys, nil
		owner.mu.Unlock()
	}
	for _, key := range keys {
		v, ok := w.timelines.Load(key)
		if ok && v.(*timelineRecorder).owner == owner && w.timelines.CompareAndDelete(key, v) {
			v.(*timelineRecorder).Flush()
		}
	}
}

// resume continues the numbering after the attempt's stored rows. Until it
// has read them the recorder writes nothing, so it never repeats a seq; each
// write tries again. A store that keeps no rows has none to continue.
func (r *timelineRecorder) resume(ctx context.Context) {
	lister, ok := r.store.(models.TimelineLister)
	if !ok {
		r.resumed = true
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
	r.resumed = true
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
		r.Add("tool_update", string(c.ToolCallId), fmt.Sprintf("%s %s", status, toolOutput(c)))
	case u.Plan != nil:
		r.Add("plan", "", marshal(u.Plan.Entries))
	}
}

// toolOutput is what a tool call returned. ACP makes rawOutput optional, and an
// agent may send the output as content alone, as agenth does.
func toolOutput(c *acpsdk.SessionToolCallUpdate) string {
	if c.RawOutput != nil {
		return marshal(c.RawOutput)
	}
	var out []string
	for _, part := range c.Content {
		if part.Content != nil && part.Content.Content.Text != nil {
			out = append(out, part.Content.Content.Text.Text)
		} else {
			out = append(out, marshal(part))
		}
	}
	return strings.Join(out, "\n")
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
	if !r.resumed {
		r.resume(context.Background())
	}
	if r.capped || !r.resumed {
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
