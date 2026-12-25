package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/gateway"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/queue/safety"
	"agentd/internal/sandbox"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

// A call that never started its agent is still a call: the failed start is
// recorded in ai_calls, as a provider error is (T-076, PR 185 review).
func TestACPCallRecordsAFailedStart(t *testing.T) {
	t.Parallel()
	script := fakeagent.Script(report(map[string]any{"summary": "done"}))
	w, _, task, project, profile, sink, _ := acpFixture(t, script, false)
	w.acp.Start = func([]string, string, string) (ACPRun, error) { return ACPRun{}, errors.New("jail unavailable") }
	w.dispatchProcess(context.Background(), task, project, profile)
	recs := sink.all()
	if len(recs) != 1 || recs[0].Outcome != spec.OutcomeFailed || recs[0].Provider != route.KindACP {
		t.Fatalf("records = %+v, want one failed acp record for the start that failed", recs)
	}
}

// T-076 (PR 194 review): an ACP completion is no provider request, so on a
// HALF_OPEN breaker it asks the provider probe; the probe's verdict moves the
// breaker, and an ACP-only queue does not stay at one task at a time.
func TestACPCompletionOnAHalfOpenBreakerRunsTheProviderProbe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		probe error
		want  safety.BreakerState
	}{
		{"provider up", nil, safety.BreakerClosed},
		{"provider down", models.ErrLLMUnreachable, safety.BreakerOpen},
	} {
		store, task, _, _ := acpTask(t, "work", "do the thing", false)
		breaker := safety.NewCircuitBreaker()
		for breaker.State() != safety.BreakerOpen { // the outage that tripped it
			breaker.RecordError(models.ErrLLMUnreachable)
		}
		breaker.ForceStateForTest(safety.BreakerHalfOpen, time.Now())
		probes := 0
		w := NewWorker(store, nil, &routingTestSandbox{}, breaker, &mockEventSink{}, WorkerOptions{
			ProviderProbe: func(context.Context) error { probes++; return tc.probe },
		})
		ctx := context.WithValue(context.Background(), skipGlobalBreakerSuccessKey{}, true)
		if !w.commitSucceeded(ctx, task, sandbox.Result{Success: true}, nil) {
			t.Fatalf("%s: commitSucceeded did not persist the result", tc.name)
		}
		if probes != 1 || breaker.State() != tc.want {
			t.Errorf("%s: probes = %d, breaker = %s; want 1 probe and %s", tc.name, probes, breaker.State(), tc.want)
		}
	}
}

// T-076 (PR 183 review): a planning stage routed to an acp agent reads the
// workspace (the raised-level split rule exists so an L3 agent can look at
// the code) and still cannot write: it runs read-only, not with no access,
// so a preset that asks before a read is answered like one that does not.
func TestACPRoutedPlanningStageMayReadTheWorkspace(t *testing.T) {
	t.Parallel()
	w, _, task, project, _, _, roLog := acpFixture(t, "split me", true)
	ctx, cancel := context.WithTimeout(gateway.WithTaskID(context.Background(), task.ID), 30*time.Second)
	defer cancel()
	script := fakeagent.Script(
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindRead, Title: "read", RawInput: map[string]any{"path": "main.go"}}},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindEdit, Title: "write", RawInput: map[string]any{"path": "main.go", "content": "x"}}},
		validReport)
	res, err := w.taskCreationAgent(task, project).Call(ctx, stage.StageRequest{
		Stage: stage.StageTaskCreation, Purpose: gateway.PurposeCreateSplitTask,
		Context:  []spec.PromptMessage{{Role: "user", Content: script}},
		Contract: stage.NewContract[acpOut](), AgentID: task.AgentID, Attrs: gateway.AttrsForTask(true),
	})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if got := res.Progress; !strings.Contains(got, "permission: allow_once") || !strings.Contains(got, "permission: reject_once") {
		t.Fatalf("agent text = %q; want the read allowed and the write refused", got)
	}
	if got := roLog.all(); len(got) != 1 || !got[0] {
		t.Fatalf("readOnly args = %v; want the workspace bound read-only", got)
	}
}

// A run cut by a limit is retried with the reason, not only "no outcome".
func TestARunStoppedByALimitSaysSoInItsRetry(t *testing.T) {
	t.Parallel()
	secret := "Authorization: Bearer " + strings.Repeat("s3cr3t", 6)
	w, store, task, project, profile, _, _ := acpFixture(t, fakeagent.Script(
		fakeagent.Step{Message: "Stopped after 540s; the parser is half done. " + secret}, fakeagent.Step{Stop: "max_turn_requests"}), false)
	sink := &mockEventSink{}
	w.sink = sink
	w.dispatchProcess(context.Background(), task, project, profile)
	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil || got.RetryCount != 1 {
		t.Fatalf("task = %+v, %v; want one retry spent", got, err)
	}
	for _, e := range sink.events {
		if strings.Contains(e.Payload, "s3cr3t") {
			t.Errorf("%s event holds a secret from the agent's text: %s", e.Type, e.Payload)
		}
	}
	for _, e := range sink.events {
		if e.Type == "RETRY" && strings.Contains(e.Payload, "max_turn_requests") && strings.Contains(e.Payload, "the parser is half done") {
			return
		}
	}
	t.Fatalf("events = %+v; want a RETRY with the stop reason and the agent's last words", sink.events)
}

func TestLastWordsKeepsTheEnd(t *testing.T) {
	t.Parallel()
	got := lastWords(strings.Repeat("é", maxLastWords) + "the end\n")
	if !strings.HasSuffix(got, "the end") || len(got) > maxLastWords+3 || strings.ContainsRune(got, '\uFFFD') || lastWords(" ok ") != "ok" {
		t.Fatalf("lastWords = %q", got)
	}
}
