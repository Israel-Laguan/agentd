package worker

import (
	"context"
	"encoding/json"
	"errors"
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
	return testRecorderFor(sink, testTask(taskID, 2))
}

func testRecorderFor(sink models.EventSink, task models.Task) *timelineRecorder {
	return &timelineRecorder{sink: sink, scrub: sandbox.NewScrubber(nil), taskID: task.ID, projectID: task.ProjectID, attempt: task.RetryCount, agent: "fake"}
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

// An agent may send a tool's output as content alone, as agenth does.
func TestTimelineShowsToolOutputSentAsContent(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	failed := acpsdk.ToolCallStatusFailed
	content := []acpsdk.ToolCallContent{acpsdk.ToolContent(acpsdk.TextBlock("exit status 2: undefined: foo"))}
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c1", Status: &failed, Content: content}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c2", Status: &failed, Content: content, RawOutput: map[string]any{"exit": 2}}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c3", Content: []acpsdk.ToolCallContent{acpsdk.ToolDiffContent("main.go", "package main")}}})
	r.Flush()
	got := sink.timeline(t, "t1")
	if len(got) != 3 || !strings.Contains(got[0].Summary, "undefined: foo") || !strings.Contains(got[1].Summary, `"exit":2`) || !strings.Contains(got[2].Summary, "main.go") {
		t.Fatalf("rows = %+v; want the content text, the raw output where there is one, and the diff", got)
	}
}

func TestTimelineSeqIncreasesPerTaskWithConcurrentWorkers(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	w := NewWorker(nil, nil, nil, nil, sink, WorkerOptions{})
	var wg sync.WaitGroup
	// Four goroutines per task, each asking the worker for the recorder: they must share one.
	for _, id := range []string{"a", "b"} {
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					w.timelineFor(context.Background(), testTask(id, 0), "").Add("routing", "", "step")
				}
			}()
		}
	}
	wg.Wait()
	for _, id := range []string{"a", "b"} {
		got := sink.timeline(t, id)
		if len(got) != 200 {
			t.Fatalf("task %s: %d events, want 200", id, len(got))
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

// The credential hook refuses a call with one of these, but the row with the
// call's input is stored before the agent asks.
func TestTimelineRedactsWhatTheCredentialHookRefuses(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("Ab1", 12)
	for _, secret := range []string{
		"gho_" + body, "github_pat_" + body, "xoxs-" + body,
		"-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n" + body + "\n-----END RSA PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----\n" + body, // cut short
		"-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-256-CBC," + body + "\n\n" + body + "\n-----END RSA PRIVATE KEY-----",
		"export 'API_KEY'='two words " + body + "'",
		"SK-" + body, "bearer " + body, "passwd=" + body, "Credential: " + body,
		`{"password": "` + body + `", "path": "a.go"}`, `{"token":"two words ` + body + `"}`,
	} {
		sink := &lockedSink{}
		newTestRecorder(sink, "t1").OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{
			ToolCallId: "c1", RawInput: map[string]any{"content": "key: " + secret}}})
		if payload := sink.events[0].Payload; strings.Contains(payload, body) || strings.Contains(payload, "Proc-Type") || strings.Contains(payload, "DEK-Info") || !strings.Contains(payload, "[REDACTED]") {
			t.Errorf("stored payload leaks a secret: %s", payload)
		}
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
	if len(got) != 1 {
		t.Fatalf("%d rows for one run of 1000 thought chunks, want 1", len(got))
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
	rec := testRecorderFor(sink, task)
	a := fakeACPAgent(t, rec.Permit(ACPPermitter(task, taskHooks, w.hooks)))
	a.Timeline = rec
	_, err := runACPStage(t, a, stage.AccessWrite, false,
		fakeagent.Step{Message: "starting"},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindExecute, RawInput: map[string]any{"command": "sudo id"}}},
		fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	if !errors.Is(err, acp.ErrPermissionRefused) {
		t.Fatalf("err = %v, want the turn to end on the refused permission", err)
	}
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

// One long thought is one capped row, not many: it is never stored in full.
func TestTimelineKeepsOnlyTheHeadOfAThought(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	for range 40 {
		r.OnUpdate(acpsdk.UpdateAgentThoughtText(strings.Repeat("x", 50)))
	}
	r.Flush()
	if got := sink.timeline(t, "t1"); len(got) != 1 || len(got[0].Summary) > maxTimelineSummary {
		t.Fatalf("timeline = %+v, want one row within the cap", got)
	}
}

// A secret split over chunks is redacted as one, not stored in fragments.
func TestTimelineRedactsASecretSplitAcrossChunks(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	for _, part := range []string{"key sk-01234", "56789abcdef", "ghijklmnop done"} {
		r.OnUpdate(acpsdk.UpdateAgentThoughtText(part))
	}
	r.Flush()
	if got := sink.timeline(t, "t1"); len(got) != 1 || !strings.Contains(got[0].Summary, "[REDACTED]") || strings.Contains(got[0].Summary, "sk-") {
		t.Fatalf("timeline = %+v, want the split secret redacted", got)
	}
}

// After a restart the attempt's numbering continues from the stored rows.
func TestTimelineResumesSeqFromStoredRows(t *testing.T) {
	t.Parallel()
	store := testutil.NewFakeStore()
	task := testTask("t1", 1)
	first := NewWorker(store, nil, nil, nil, storeSink{store}, WorkerOptions{})
	first.timelineFor(context.Background(), task, "").Add("routing", "", "a")
	first.timelineFor(context.Background(), task, "").Add("routing", "", "b")
	restarted := NewWorker(store, nil, nil, nil, storeSink{store}, WorkerOptions{})
	restarted.timelineFor(context.Background(), task, "").Add("retry", "", "c")
	rows, _ := store.ListTimelineByTask(context.Background(), "t1")
	var e TimelineEvent
	if err := json.Unmarshal([]byte(rows[len(rows)-1].Payload), &e); err != nil || len(rows) != 3 || e.Seq != 3 {
		t.Fatalf("rows = %d, last = %+v (%v); want seq 3 after the restart", len(rows), e, err)
	}
}

// storeSink persists emitted events in the store, as the daemon's sink does.
type storeSink struct{ models.KanbanStore }

func (s storeSink) Emit(ctx context.Context, ev models.Event) error { return s.AppendEvent(ctx, ev) }

// A recorder that cannot read the attempt's stored rows writes none until it
// can, so it never repeats a seq the attempt already used.
func TestTimelineWithoutItsHistoryNeverRepeatsASeq(t *testing.T) {
	t.Parallel()
	store := testutil.NewFakeStore()
	task := testTask("t1", 1)
	first := NewWorker(store, nil, nil, nil, storeSink{store}, WorkerOptions{})
	first.timelineFor(context.Background(), task, "").Add("routing", "", "a")
	first.timelineFor(context.Background(), task, "").Add("routing", "", "b")
	broken := &flakyTimelines{KanbanStore: store, fail: true}
	restarted := NewWorker(broken, nil, nil, nil, storeSink{store}, WorkerOptions{})
	r := restarted.timelineFor(context.Background(), task, "")
	r.Add("retry", "", "lost")
	broken.fail = false
	r.Add("retry", "", "c")
	rows, _ := store.ListTimelineByTask(context.Background(), "t1")
	seqs := map[int]bool{}
	for _, row := range rows {
		var e TimelineEvent
		_ = json.Unmarshal([]byte(row.Payload), &e)
		if seqs[e.Seq] {
			t.Fatalf("seq %d written twice: %d rows", e.Seq, len(rows))
		}
		seqs[e.Seq] = true
	}
	if len(rows) != 3 || !seqs[3] {
		t.Fatalf("rows = %d, seqs = %v; want a, b, then c as seq 3", len(rows), seqs)
	}
}

func TestTimelineWritesAnInputWhoseFirstRowWasSkipped(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	broken := &flakyTimelines{KanbanStore: testutil.NewFakeStore(), fail: true}
	r.store = broken
	update := acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c1", RawInput: map[string]any{"path": "a.go"}}}
	r.OnUpdate(update)
	broken.fail = false
	r.OnUpdate(update)
	r.OnUpdate(update)
	got := sink.timeline(t, "t1")
	if len(got) != 2 || !strings.Contains(got[0].Summary, "a.go") || strings.Contains(got[1].Summary, "a.go") {
		t.Fatalf("timeline = %+v, want the input once, on the first row written", got)
	}
}

// flakyTimelines fails ListTimelineByTask while fail is set.
type flakyTimelines struct {
	models.KanbanStore
	fail bool
}

func (s *flakyTimelines) ListTimelineByTask(ctx context.Context, taskID string) ([]models.Event, error) {
	if s.fail {
		return nil, errors.New("history unavailable")
	}
	return s.KanbanStore.(models.TimelineLister).ListTimelineByTask(ctx, taskID)
}

// opencode starts a call with no input and sends it later, more than once (B-121).
func TestTimelineShowsAnInputThatArrivesLate(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	r := newTestRecorder(sink, "t1")
	running, done := acpsdk.ToolCallStatusInProgress, acpsdk.ToolCallStatusCompleted
	input := map[string]any{"filePath": "main.go"}
	locations := []acpsdk.ToolCallLocation{{Path: "/ws/new.go"}}
	long := map[string]any{"path": "new.go", "content": strings.Repeat("y", 2*maxTimelineSummary)}
	r.OnUpdate(acpsdk.SessionUpdate{ToolCall: &acpsdk.SessionUpdateToolCall{ToolCallId: "c1", Title: "read", Kind: acpsdk.ToolKindRead, Status: acpsdk.ToolCallStatusPending, RawInput: map[string]any{}}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c1", Status: &running, RawInput: input}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c1", Status: &done, RawInput: input, RawOutput: "ok"}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCallUpdate: &acpsdk.SessionToolCallUpdate{ToolCallId: "c2", Status: &running, Locations: locations, RawInput: long}})
	r.OnUpdate(acpsdk.SessionUpdate{ToolCall: &acpsdk.SessionUpdateToolCall{ToolCallId: "c3", Title: "w", Kind: acpsdk.ToolKindEdit, Status: running, Locations: locations, RawInput: long}})
	got := sink.timeline(t, "t1")
	if len(got) != 5 || got[1].Summary != `in_progress {"filePath":"main.go"} ` || got[2].Summary != `completed "ok"` {
		t.Fatalf("timeline = %+v, want the input once, on the update that brought it", got)
	}
	if !strings.HasPrefix(got[3].Summary, `in_progress /ws/new.go {"content":"yyy`) || !strings.HasPrefix(got[4].Summary, `w [edit] in_progress /ws/new.go {"content":"yyy`) {
		t.Fatalf("rows = %q, %q, want the file named before a content too long for the row", got[3].Summary, got[4].Summary)
	}
}
