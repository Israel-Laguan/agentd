package worker

import (
	"context"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
)

func TestACPClarifiesBeforeStartingSession(t *testing.T) {
	ctx := context.Background()
	w, store, task, project, profile, _, log := acpFixture(t, "Fix bug", false)
	w.stageAgent = &stageRecorder{output: needsClarificationJSON}
	w.dispatchProcess(ctx, task, project, profile)
	got := mustGetTask(t, store, task.ID)
	if got.State != models.TaskStateBlocked {
		t.Errorf("state = %s, want BLOCKED", got.State)
	}
	if starts, _ := log.runs(); len(starts) != 0 {
		t.Errorf("ACP sessions = %d, want 0", len(starts))
	}
	children, err := store.ListChildTasks(ctx, task.ID)
	if err != nil || len(children) != 1 || !strings.Contains(children[0].Title, "Which env?") {
		t.Fatalf("clarification subtasks = %+v, %v; want the elicited question", children, err)
	}
}

func TestACPMissingCredentialStopsBeforeClarification(t *testing.T) {
	const envKey = "TEST_ACP_SESSION_START_CREDENTIAL"
	t.Setenv(envKey, "")
	ctx := context.Background()
	store, task, project, profile := acpTask(t, "Fix bug", "fix it", false)
	runtime, _, log := acpRuntime(t)
	w := NewHostWorker(store, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{
		Routes: acpRoutes(), ACP: runtime, ToolCredentials: map[string]string{"github": envKey},
	})
	elicitor := &stageRecorder{output: needsClarificationJSON}
	w.stageAgent = elicitor
	w.dispatchProcess(ctx, task, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateFailed {
		t.Fatalf("state = %s, want FAILED", got)
	}
	if starts, _ := log.runs(); len(starts) != 0 || len(elicitor.reqs) != 0 {
		t.Fatalf("ACP sessions = %d, clarification calls = %d; want neither", len(starts), len(elicitor.reqs))
	}
	children, err := store.ListChildTasks(ctx, task.ID)
	if err != nil || len(children) != 0 {
		t.Fatalf("clarification subtasks = %+v, %v; want none", children, err)
	}
	events, err := store.ListEventsByTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	for _, event := range events {
		if event.Type == models.EventTypeResult && strings.Contains(event.Payload, envKey) {
			return
		}
	}
	t.Fatalf("events = %+v; want the missing credential named in the failure", events)
}

func TestACPSkipsClarificationWithBuiltinCriteriaRules(t *testing.T) {
	ctx := context.Background()
	script := fakeagent.Script(report(map[string]any{"summary": "done"}))
	w, store, task, project, profile, _, log := acpFixture(t, script, false)
	task.Description = strings.Repeat("Detailed requirements for the task. ", 20)
	task.SuccessCriteria = []string{"the task is complete"}
	elicitor := &stageRecorder{output: needsClarificationJSON}
	w.stageAgent = elicitor
	w.dispatchProcess(ctx, task, project, profile)
	if len(elicitor.reqs) != 0 {
		t.Fatalf("clarification calls = %d, want 0", len(elicitor.reqs))
	}
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateCompleted {
		t.Fatalf("state = %s, want COMPLETED", got)
	}
	if starts, _ := log.runs(); len(starts) != 1 {
		t.Fatalf("ACP sessions = %d, want 1", len(starts))
	}
}

func TestACPCompletionChecksSuccessCriteria(t *testing.T) {
	ctx := context.Background()
	script := fakeagent.Script(report(map[string]any{"summary": "done"}))
	w, store, task, project, profile, _, _ := acpFixture(t, script, false)
	task.SuccessCriteria = []string{"missing.go exists"}
	w.dispatchProcess(ctx, task, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateFailedRequiresHuman {
		t.Fatalf("state = %s, want FAILED_REQUIRES_HUMAN", got)
	}
}

func TestACPCompletionChecksOpenBreakdown(t *testing.T) {
	ctx := context.Background()
	script := fakeagent.Script(report(map[string]any{"summary": "done"}))
	w, store, task, project, profile, _, _ := acpFixture(t, script, false)
	_, _, err := store.BlockTaskWithSubtasks(ctx, task.ID, task.UpdatedAt, []models.DraftTask{{Title: "open subtask", SplitChild: true}})
	if err != nil {
		t.Fatal(err)
	}
	running, err := store.MarkTaskRunning(ctx, task.ID, task.UpdatedAt, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.dispatchProcess(ctx, *running, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateFailedRequiresHuman {
		t.Fatalf("state = %s, want FAILED_REQUIRES_HUMAN", got)
	}
}

func TestACPAskHumanBlocksTaskWithQuestion(t *testing.T) {
	ctx := context.Background()
	question := "Which output format did the client ask for?"
	script := fakeagent.Script(fakeagent.Step{Tool: &fakeagent.Tool{
		Name: "ask_human", Args: map[string]any{"question": question, "options": []string{"CSV", "JSON"}},
	}})
	w, store, task, project, profile, _, log := acpFixture(t, script, false)
	path := withAuditFile(t, w)
	w.dispatchProcess(ctx, task, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateBlocked {
		t.Fatalf("state = %s, want BLOCKED", got)
	}
	children, err := store.ListChildTasks(ctx, task.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("clarification subtasks = %+v, %v; want one", children, err)
	}
	if !strings.HasPrefix(children[0].Title, models.HITLSubtaskTitleClarification) || !strings.Contains(children[0].Description, question) {
		t.Fatalf("clarification = %+v, want the agent's question", children[0])
	}
	if starts, _ := log.runs(); len(starts) != 1 {
		t.Fatalf("ACP sessions = %d, want 1", len(starts))
	}
	if msg, err := w.attemptHandoffMessage(ctx, task, project); err != nil || msg != nil {
		t.Fatalf("human stop left a failed-attempt handoff: %v, %v", msg, err)
	}
	if got := auditTypesFor(t, path, task.ID); len(got) != 2 || got[0] != "task_start" || got[1] != "task_suspended" {
		t.Fatalf("task audit records = %v, want [task_start task_suspended]", got)
	}
}

func TestACPResumedRunReceivesClarificationAnswer(t *testing.T) {
	ctx := context.Background()
	script := fakeagent.Script(fakeagent.Step{Echo: "CSV-ANSWER"})
	w, store, task, project, profile, _, _ := acpFixture(t, script, false)
	if err := w.AskHuman(ctx, task, "Which output format?", nil); err != nil {
		t.Fatalf("AskHuman: %v", err)
	}
	children, err := store.ListChildTasks(ctx, task.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("clarification subtasks = %+v, %v; want one", children, err)
	}
	if err := store.AddComment(ctx, models.Comment{TaskID: children[0].ID, Author: models.CommentAuthorUser, Body: "CSV-ANSWER"}); err != nil {
		t.Fatalf("add answer: %v", err)
	}
	if _, err := store.UpdateTaskState(ctx, children[0].ID, children[0].UpdatedAt, models.TaskStateCompleted); err != nil {
		t.Fatalf("complete clarification: %v", err)
	}
	queued := requeueParentTask(t, store, ctx, task.ID)
	running, err := store.MarkTaskRunning(ctx, queued.ID, queued.UpdatedAt, 1)
	if err != nil {
		t.Fatalf("mark running: %v", err)
	}
	w.dispatchProcess(ctx, *running, project, profile)
	got := mustGetTask(t, store, task.ID)
	if got.State != models.TaskStateCompleted {
		t.Fatalf("state = %s, want COMPLETED", got.State)
	}
	events, err := store.ListEventsByTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	for _, event := range events {
		if event.Type == models.EventTypeResult && strings.Contains(event.Payload, "CSV-ANSWER") {
			return
		}
	}
	t.Fatalf("events = %+v; want the answer echoed from the ACP prompt in the result", events)
}

func TestACPReviewFinalizesWithoutSecondRun(t *testing.T) {
	ctx := context.Background()
	script := fakeagent.Script(report(map[string]any{"summary": "draft from ACP"}))
	w, store, task, project, profile, _, log := acpFixture(t, script, false)
	profile.RequireReview = true
	w.gateway = &batchTrackingGateway{}
	w.stageAgent = &stageRecorder{output: `{"needs_clarification":false}`}
	path := withAuditFile(t, w)
	w.dispatchProcess(ctx, task, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateBlocked {
		t.Fatalf("state = %s, want BLOCKED for review", got)
	}
	if starts, _ := log.runs(); len(starts) != 1 {
		t.Fatalf("ACP sessions = %d, want 1", len(starts))
	}
	if got := auditTypesFor(t, path, task.ID); len(got) != 2 || got[1] != "task_review" {
		t.Fatalf("audit records = %v, want [task_start task_review]", got)
	}
	completeReviewSubtask(t, store, ctx, task.ID)
	queued := requeueParentTask(t, store, ctx, task.ID)
	running, err := store.MarkTaskRunning(ctx, queued.ID, queued.UpdatedAt, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.dispatchProcess(ctx, *running, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateCompleted {
		t.Fatalf("state = %s, want COMPLETED", got)
	}
	if starts, _ := log.runs(); len(starts) != 1 {
		t.Fatalf("ACP sessions = %d, want no second run", len(starts))
	}
}
