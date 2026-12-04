package worker

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/sandbox"
	"agentd/internal/stage"
	"agentd/internal/testutil"

	acpsdk "github.com/coder/acp-go-sdk"
)

// lockedSink is a mockEventSink that two recorders may share.
type lockedSink struct {
	mu     sync.Mutex
	events []models.Event
}

func (s *lockedSink) Emit(_ context.Context, ev models.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

// timeline returns the TIMELINE payloads stored for taskID, in emit order.
func (s *lockedSink) timeline(t *testing.T, taskID string) []TimelineEvent {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []TimelineEvent
	for _, ev := range s.events {
		if ev.Type != models.EventTypeTimeline || ev.TaskID.String != taskID {
			continue
		}
		var e TimelineEvent
		if err := json.Unmarshal([]byte(ev.Payload), &e); err != nil {
			t.Fatalf("timeline payload %q: %v", ev.Payload, err)
		}
		out = append(out, e)
	}
	return out
}

func testTask(id string, attempt int) models.Task {
	t := models.Task{ProjectID: "p1", RetryCount: attempt}
	t.ID = id
	return t
}

func newTestRecorder(sink models.EventSink, taskID string) *timelineRecorder {
	task := testTask(taskID, 2)
	return &timelineRecorder{ctx: context.Background(), sink: sink, scrub: sandbox.NewScrubber(nil), task: task, agent: "fake"}
}

func kinds(events []TimelineEvent) string {
	var ks []string
	for _, e := range events {
		ks = append(ks, e.Kind)
	}
	return strings.Join(ks, ",")
}

func TestTimelineMapsAnUpdateStreamInOrder(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	r.OnUpdate(acpsdk.UpdateAgentMessageText("hello"))
	r.OnUpdate(acpsdk.SessionUpdate{ToolCall: &acpsdk.SessionUpdateToolCall{ToolCallId: "c1", Title: "run tests", Kind: acpsdk.ToolKindExecute, Status: acpsdk.ToolCallStatusPending}})
	done := acpsdk.ToolCallStatusCompleted
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c1", Status: &done}})
	r.OnUpdate(acpsdk.SessionUpdate{Plan: &acpsdk.SessionUpdatePlan{Entries: []acpsdk.PlanEntry{{Content: "step one", Status: acpsdk.PlanEntryStatusPending}}}})
	r.Add("permission", "", "denied: command blocked")
	r.Flush()

	got := sink.timeline(t, "t1")
	if want := "message,tool_call,tool_update,plan,permission"; kinds(got) != want {
		t.Fatalf("kinds = %s, want %s", kinds(got), want)
	}
	for i, e := range got {
		if e.Seq != i+1 || e.Attempt != 2 || e.Agent != "fake" {
			t.Fatalf("event %d = %+v, want seq %d attempt 2 agent fake", i, e, i+1)
		}
	}
	if got[1].CorrelationID != "c1" || got[2].CorrelationID != "c1" {
		t.Fatalf("tool call and update correlation = %q, %q; want both c1", got[1].CorrelationID, got[2].CorrelationID)
	}
}

func TestTimelineSeqIncreasesPerTaskWithConcurrentWorkers(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := newTestRecorder(sink, id)
			for range 50 {
				r.Add("routing", "", "step")
			}
		}()
	}
	wg.Wait()
	for _, id := range []string{"a", "b"} {
		got := sink.timeline(t, id)
		if len(got) != 50 {
			t.Fatalf("task %s: %d events, want 50", id, len(got))
		}
		for i, e := range got {
			if e.Seq != i+1 {
				t.Fatalf("task %s: event %d has seq %d, want %d", id, i, e.Seq, i+1)
			}
		}
	}
}

func TestTimelineRedactsSecretsBeforeStorage(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	r.OnUpdate(acpsdk.SessionUpdate{ToolCall: &acpsdk.SessionUpdateToolCall{
		ToolCallId: "c1", Title: "deploy", Kind: acpsdk.ToolKindExecute,
		RawInput: map[string]any{"command": "curl -H 'Authorization: Bearer abc123.def' https://x"},
	}})
	r.OnUpdate(acpsdk.UpdateAgentThoughtText("my api_key=sk-0123456789abcdefghijkl is set"))
	r.Flush()
	for _, ev := range sink.events {
		if strings.Contains(ev.Payload, "abc123.def") || strings.Contains(ev.Payload, "sk-0123456789") {
			t.Fatalf("stored payload leaks a secret: %s", ev.Payload)
		}
	}
	if !strings.Contains(sink.events[0].Payload, "[REDACTED]") {
		t.Fatalf("payload = %s, want [REDACTED]", sink.events[0].Payload)
	}
}

func TestTimelineCoalescesChunksAndCapsRows(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	for range 1000 {
		r.OnUpdate(acpsdk.UpdateAgentThoughtText("tok "))
	}
	r.Flush()
	got := sink.timeline(t, "t1")
	if len(got) >= 1000 {
		t.Fatalf("%d rows for 1000 thought chunks, want them coalesced", len(got))
	}
	for _, e := range got {
		if len(e.Summary) > maxTimelineSummary {
			t.Fatalf("summary of %d chars exceeds the %d cap", len(e.Summary), maxTimelineSummary)
		}
	}
	// Distinct tool calls cannot coalesce: the cap must still hold.
	for i := range 2 * maxTimelineRows {
		r.Add("routing", "", string(rune('a'+i%26)))
	}
	got = sink.timeline(t, "t1")
	if len(got) > maxTimelineRows+1 || got[len(got)-1].Kind != "truncated" {
		t.Fatalf("%d rows, last kind %q; want at most %d plus one truncated row", len(got), got[len(got)-1].Kind, maxTimelineRows)
	}
}

// A real agent, a real permitter: the denial lands as a permission row and as
// its own ACP_PERMISSION_DENIED event, with no TOOL_RESULT.
func TestACPAgentRecordsTimelineAndDenial(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	task := testTask("t1", 0)
	w := NewWorker(nil, nil, &batchCountingSandbox{}, nil, sink, WorkerOptions{})
	taskHooks, _ := w.MountAgenticHooks(models.Project{}, models.AgentProfile{})
	rec := &timelineRecorder{ctx: context.Background(), sink: sink, scrub: sandbox.NewScrubber(nil), task: task, agent: "fake"}
	a := fakeACPAgent(t, rec.Permit(ACPPermitter(task, taskHooks, w.hooks)))
	a.Timeline = rec
	_, _ = runACPStage(t, a, stage.AccessWrite, false,
		fakeagent.Step{Message: "starting"},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindExecute, RawInput: map[string]any{"command": "sudo id"}}},
		fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	_ = acp.ErrPermissionRefused
	got := sink.timeline(t, "t1")
	if !strings.Contains(kinds(got), "message") || !strings.Contains(kinds(got), "permission") {
		t.Fatalf("kinds = %s, want a message and a permission row", kinds(got))
	}
	var denied, toolResults int
	for _, ev := range sink.events {
		switch ev.Type {
		case models.EventTypeACPPermissionDenied:
			denied++
		case models.EventTypeToolResult:
			toolResults++
		}
	}
	if denied != 1 || toolResults != 0 {
		t.Fatalf("denied events = %d, tool results = %d; want 1 and 0", denied, toolResults)
	}
}

// agentd's own decisions share one recorder per attempt, so seq stays strictly
// increasing across the places that write them.
func TestWorkerTimelineSharesSeqPerAttempt(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	w := NewWorker(nil, nil, nil, nil, sink, WorkerOptions{})
	task := testTask("t1", 1)
	w.timelineFor(context.Background(), task, "fake").Add("routing", "", "a")
	w.timelineFor(context.Background(), task, "").Add("golden", "", "b")
	next := testTask("t1", 2)
	w.timelineFor(context.Background(), next, "").Add("retry", "", "c")
	got := sink.timeline(t, "t1")
	if kinds(got) != "routing,golden,retry" || got[0].Seq != 1 || got[1].Seq != 2 || got[2].Seq != 1 || got[1].Agent != "fake" {
		t.Fatalf("timeline = %+v, want one seq run per attempt and the agent kept", got)
	}
}

func TestRequeueWritesARetryRow(t *testing.T) {
	t.Parallel()
	fake := testutil.NewFakeStore()
	running := runningTask(t, fake)
	sink := &lockedSink{}
	w := NewWorker(fake, nil, nil, nil, sink, WorkerOptions{})
	w.requeue(context.Background(), running, "golden checks failed")
	if got := sink.timeline(t, running.ID); kinds(got) != "retry" || !strings.Contains(got[0].Summary, "golden checks failed") {
		t.Fatalf("timeline = %+v, want one retry row", got)
	}
}
