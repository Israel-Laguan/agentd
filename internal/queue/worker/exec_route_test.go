package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/config"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/sandbox"
	"agentd/internal/testutil"
)

// execRoute picks the upgrade agent, then the agent a profile is named after,
// then the stage's route (B-131, B-136).
func TestExecRoute(t *testing.T) {
	t.Parallel()
	routes := acpRoutes()
	routes.Agents["strong"] = route.Agent{Kind: route.KindACP, Preset: "fake", Level: spec.LevelL3}
	w := &Worker{routes: routes, tuner: planning.NewParameterTuner(config.HealingConfig{Enabled: true, UpgradeModel: "strong"})}
	for name, tc := range map[string]struct {
		agentID     string
		retries     int
		agent, rule string
	}{
		"the default profile":              {"default", 0, "coder", route.RuleDefault},
		"a profile named after no agent":   {"second", 0, "coder", route.RuleDefault},
		"a profile named after a model":    {"quick", 0, "coder", route.RuleDefault},
		"a profile named after an agent":   {"strong", 0, "strong", route.RulePin},
		"a plain retry":                    {"default", 2, "coder", route.RuleDefault},
		"the upgrade step":                 {"default", 3, "strong", planning.HealingStepUpgradeModel},
		"the upgrade step, agent assigned": {"coder", 3, "strong", planning.HealingStepUpgradeModel},
	} {
		d, a, ok := w.execRoute(models.Task{AgentID: tc.agentID, RetryCount: tc.retries})
		if !ok || d.Agent != tc.agent || d.Rule != tc.rule || a.Kind != route.KindACP {
			t.Errorf("%s: route = %+v, %v; want %s by %s", name, d, ok, tc.agent, tc.rule)
		}
	}
	w.routes.Stages = nil
	if _, _, ok := w.execRoute(models.Task{AgentID: "second"}); ok {
		t.Error("a task with no exec.turn route found one")
	}
}

// The attempt after the upgrade step runs on the upgrade agent, not only the
// event that says so.
func TestUpgradeAttemptRunsOnTheUpgradeAgent(t *testing.T) {
	t.Parallel()
	w, store, task, project, profile, sink, _ := acpFixture(t, fakeagent.Script(report(map[string]any{"summary": "done"})), false)
	w.routes.Agents["strong"] = w.routes.Agents["coder"]
	w.tuner = planning.NewParameterTuner(config.HealingConfig{Enabled: true, UpgradeModel: "strong"})
	task.RetryCount = 3
	w.dispatchProcess(context.Background(), task, project, profile)
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateCompleted {
		t.Fatalf("state = %s, want COMPLETED", got)
	}
	if recs := sink.all(); len(recs) != 1 || recs[0].RoutedAgent != "strong" {
		t.Fatalf("records = %+v, want one call on strong", recs)
	}
}

// A task a person stopped between its claim and its run never starts an agent.
func TestAStoppedTaskNeverStartsItsAgent(t *testing.T) {
	t.Parallel()
	w, store, task, project, profile, _, log := acpFixture(t, fakeagent.Script(report(map[string]any{"summary": "done"})), false)
	if _, err := store.UpdateTaskState(context.Background(), task.ID, task.UpdatedAt, models.TaskStateFailed); err != nil {
		t.Fatal(err)
	}
	w.dispatchProcess(context.Background(), task, project, profile)
	if starts, _ := log.runs(); len(starts) != 0 {
		t.Fatalf("agent runs = %v, want none", starts)
	}
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateFailed {
		t.Fatalf("state = %s, want FAILED", got)
	}
}

type unreadableStore struct{ *testutil.FakeKanbanStore }

func (unreadableStore) GetTask(context.Context, string) (*models.Task, error) {
	return nil, errors.New("database is locked")
}

// A task whose state cannot be read may have been stopped, so its agent does
// not start. It keeps its state, for the stale sweep to requeue.
func TestATaskThatCannotBeReadNeverStartsItsAgent(t *testing.T) {
	t.Parallel()
	w, store, task, project, profile, _, log := acpFixture(t, fakeagent.Script(report(map[string]any{"summary": "done"})), false)
	w.store = unreadableStore{store}
	w.dispatchProcess(context.Background(), task, project, profile)
	if starts, _ := log.runs(); len(starts) != 0 {
		t.Fatalf("agent runs = %v, want none", starts)
	}
	if got := mustGetTask(t, store, task.ID).State; got != models.TaskStateRunning {
		t.Fatalf("state = %s, want RUNNING", got)
	}
}

// Cancelling a run ends its agent and leaves the task as the person set it.
func TestACancelledRunEndsItsAgent(t *testing.T) {
	t.Parallel()
	store, task, project, profile := acpTask(t, fakeagent.Script(fakeagent.Step{Touch: "started", SleepMS: 60_000}), "hang", false)
	if err := os.MkdirAll(project.WorkspacePath, 0o700); err != nil { // the fake store creates no workspace
		t.Fatal(err)
	}
	rt, _, log := acpRuntime(t)
	registry := NewCancelRegistry()
	w := NewWorker(ctxWriteStore{store}, nil, &routingTestSandbox{}, nil, &mockEventSink{},
		WorkerOptions{Routes: acpRoutes(), ACP: rt, Canceller: registry, MaxRetries: 3})
	done := make(chan struct{})
	go func() { defer close(done); w.dispatchProcess(context.Background(), task, project, profile) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(project.WorkspacePath, "started")); err == nil {
			break // the agent is working on its prompt
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent never started")
		}
	}
	if _, err := store.UpdateTaskState(context.Background(), task.ID, mustGetTask(t, store, task.ID).UpdatedAt, models.TaskStateFailed); err != nil {
		t.Fatal(err)
	}
	if !registry.Cancel(task.ID, task.RunID) {
		t.Fatal("the run is not registered")
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run went on after it was cancelled")
	}
	if _, closed := log.runs(); closed != 1 {
		t.Fatalf("closed runs = %d, want 1", closed)
	}
	if got := mustGetTask(t, store, task.ID); got.State != models.TaskStateFailed || got.RetryCount != 0 {
		t.Fatalf("task = %s with %d retries, want FAILED with 0", got.State, got.RetryCount)
	}
}

// B-137: the human sees the agent's error, and why the split did not help.
func TestHealingHandoffShowsTheAgentsError(t *testing.T) {
	t.Parallel()
	store := healingSplitStore("task-bad-key")
	w := NewWorker(store, &legacyContentGateway{content: `{"subtasks":[]}`}, &routingTestSandbox{}, nil, &legacyHandoffSink{}, legacyCapOptions())
	w.handleHealingSplit(context.Background(), store.task, store.project, store.profile, "agent error: 401 invalid api key")
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.subtasks) != 1 {
		t.Fatalf("subtasks = %d, want the human task", len(store.subtasks))
	}
	for _, want := range []string{"401 invalid api key", "returned no subtasks"} {
		if !strings.Contains(store.subtasks[0].Description, want) {
			t.Errorf("human task = %q, want %q in it", store.subtasks[0].Description, want)
		}
	}
}

// The failure reaches the human task without the secrets in it.
func TestHealingHandoffScrubsTheAgentsError(t *testing.T) {
	t.Parallel()
	w, store, task, _, _, _, _ := acpFixture(t, "a", false)
	w.sandboxScrubber = sandbox.NewScrubber([]string{`custom-secret-[a-z]+`})
	w.tuner = planning.NewParameterTuner(config.HealingConfig{Enabled: true, Steps: []string{config.HealingStepHumanHandoff}})
	w.handleAgentFailure(context.Background(), task, "agent error: 401 for key custom-secret-abc")
	children, err := store.ListChildTasks(context.Background(), task.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("children = %v, %v; want the human task", children, err)
	}
	if got := children[0].Description; !strings.Contains(got, "401 for key") || strings.Contains(got, "custom-secret") {
		t.Fatalf("human task = %q, want the error without the key", got)
	}
}
