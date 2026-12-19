package worker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

// T-087: a call the driver refuses itself, before any hook, still leaves one
// denied permission row and one ACP_PERMISSION_DENIED event.
func TestDriverRefusalsLeaveOneDeniedRow(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		access stage.WorkspaceAccess
		perm   fakeagent.Permission
		reason string
	}{
		{"read-only write", stage.AccessReadOnly, fakeagent.Permission{Kind: acpsdk.ToolKindEdit, RawInput: map[string]any{"path": "a.go"}}, "read-only"},
		{"package install", stage.AccessWrite, fakeagent.Permission{Kind: acpsdk.ToolKindExecute, RawInput: map[string]any{"command": "npm install left-pad"}}, "package installs"},
		{"unknown call", stage.AccessWrite, fakeagent.Permission{Kind: acpsdk.ToolKindFetch, RawInput: map[string]any{"url": "https://x.test"}}, "not one agentd can check"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sink := &lockedSink{}
			task := testTask("t1", 0)
			w := NewWorker(nil, nil, &batchCountingSandbox{}, nil, sink, WorkerOptions{})
			taskHooks, _ := w.MountAgenticHooks(models.Project{}, models.AgentProfile{})
			rec := testRecorderFor(sink, task)
			a := fakeACPAgentFor(t, rec.Permit(ACPPermitter(task, taskHooks, w.hooks)), c.access)
			a.Timeline = rec
			perm := c.perm
			_, err := runACPStage(t, a, c.access, false,
				fakeagent.Step{Permission: &perm}, fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
			if !errors.Is(err, acp.ErrPermissionRefused) {
				t.Fatalf("err = %v, want the turn to end on the refused permission", err)
			}
			var rows []string
			for _, e := range sink.timeline(t, "t1") {
				if e.Kind == "permission" {
					rows = append(rows, e.Summary)
				}
			}
			denied := 0
			for _, ev := range sink.events {
				if ev.Type == models.EventTypeACPPermissionDenied {
					denied++
				}
			}
			if len(rows) != 1 || !strings.Contains(rows[0], "denied") || !strings.Contains(rows[0], c.reason) || denied != 1 {
				t.Fatalf("permission rows = %q, denied events = %d; want one denied row naming %q and one event", rows, denied, c.reason)
			}
		})
	}
}

func timelineCount(w *Worker) int {
	n := 0
	w.timelines.Range(func(any, any) bool { n++; return true })
	return n
}

// T-087: the attempt's recorder is flushed and freed when the attempt ends,
// however it ends.
func TestAttemptExitFreesItsTimelineRecorder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		steps  []fakeagent.Step
		cancel bool
	}{
		{"success", []fakeagent.Step{report(map[string]any{"summary": "done"})}, false},
		{"failure", []fakeagent.Step{{Stop: acpsdk.StopReasonRefusal}}, false},
		{"cancelled", []fakeagent.Step{{Message: "thinking"}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, _, task, project, profile, _, _ := acpFixture(t, fakeagent.Script(c.steps...), false)
			ctx, cancel := context.WithCancel(context.Background())
			if c.cancel {
				cancel()
			}
			defer cancel()
			w.dispatchProcess(ctx, task, project, profile)
			if n := timelineCount(w); n != 0 {
				t.Fatalf("%d timeline recorders left after the attempt; want 0", n)
			}
		})
	}
}

// A dispatch frees only the recorder it made: a golden-check retry keeps the
// retry count, so the old dispatch's late cleanup must leave the new one's.
func TestLateAttemptExitKeepsTheNextDispatchRecorder(t *testing.T) {
	t.Parallel()
	w := NewWorker(nil, nil, &batchCountingSandbox{}, nil, &lockedSink{}, WorkerOptions{})
	task := testTask("t1", 0)
	old, next := context.WithValue(context.Background(), timelineOwnerKey{}, &timelineDispatch{}), context.WithValue(context.Background(), timelineOwnerKey{}, &timelineDispatch{})
	w.timelineFor(old, task, "").Add("golden", "", "1 failed")
	w.endTimeline(old, task) // requeue frees it before READY
	routed := w.timelineFor(next, task, "opencode")
	w.endTimeline(old, task) // the old dispatch's deferred cleanup
	if got := w.timelineFor(next, task, ""); got != routed || got.agent != "opencode" {
		t.Fatalf("the next dispatch's recorder was freed by the old one (agent %q)", got.agent)
	}
	w.endTimeline(next, task)
	if n := timelineCount(w); n != 0 {
		t.Fatalf("%d recorders left; want 0", n)
	}
}

// A dispatch frees every recorder it made, including one under the retry
// count its own failure raised.
func TestAttemptExitFreesTheRecorderUnderTheRaisedRetryCount(t *testing.T) {
	t.Parallel()
	w := NewWorker(nil, nil, &batchCountingSandbox{}, nil, &lockedSink{}, WorkerOptions{})
	ctx := context.WithValue(context.Background(), timelineOwnerKey{}, &timelineDispatch{})
	w.timelineFor(ctx, testTask("t1", 0), "").Add("routing", "", "a")
	w.timelineFor(ctx, testTask("t1", 1), "opencode").Add("routing", "", "healing split")
	w.endTimeline(ctx, testTask("t1", 0)) // the defer holds the task as dispatched
	if n := timelineCount(w); n != 0 {
		t.Fatalf("%d recorders left; want 0", n)
	}
}
