package main

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/bus"
	"agentd/internal/config"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/kanban"
	agentmcp "agentd/internal/mcp"
	"agentd/internal/models"
	"agentd/internal/queue"
	"agentd/internal/sandbox"
	"agentd/internal/services"
)

// agentLog records the agent processes a runtime started and which were killed.
type agentLog struct {
	mu     sync.Mutex
	killed []bool
}

func (l *agentLog) runs() []bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]bool(nil), l.killed...)
}

func (l *agentLog) command(ctx context.Context, _ string, argv []string, _ bool) (*exec.Cmd, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.killed)
	l.killed = append(l.killed, false)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error {
		l.mu.Lock()
		l.killed[n] = true
		l.mu.Unlock()
		return cmd.Process.Kill()
	}
	return cmd, nil
}

// startTestDaemon runs a daemon with the fake ACP agent until the test ends. It
// polls once an hour, so every task a test sees start was woken (T-089).
func startTestDaemon(t *testing.T, workers int) (*kanban.Store, runtimeDeps, *agentLog) {
	t.Helper()
	dir := t.TempDir()
	base, err := kanban.OpenStore(filepath.Join(dir, "agentd.db"), filepath.Join(dir, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	if err := base.UpsertAgentProfile(context.Background(), models.AgentProfile{ID: "default", Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	store, deps := daemonStore(config.Config{}, base, runtimeDeps{bus: bus.NewInProcess(), canceller: queue.NewCancelRegistry(),
		wake: make(queue.Waker, 1), workspace: &sandbox.FSWorkspaceManager{Root: filepath.Join(dir, "projects")},
		project: newProjectService(config.Config{}, base, &sandbox.FSWorkspaceManager{Root: filepath.Join(dir, "projects")})})

	acp.Presets["daemon-test"] = acp.Preset{Command: os.Args[0], Home: func(acp.Launch) ([]string, error) {
		return []string{os.Args[0], fakeagent.Arg}, nil
	}}
	agents, sessions := &agentLog{}, &agentmcp.SessionMux{}
	server := httptest.NewServer(sessions)
	runtime := &queue.ACPRuntime{Sessions: sessions, MCPURL: server.URL, Start: func([]string, string, string) (queue.ACPRun, error) {
		home, err := os.MkdirTemp("", "agentd-acp-home")
		return queue.ACPRun{Home: home, Command: agents.command, Close: func() { _ = os.RemoveAll(home) }}, err
	}}
	routes := route.Table{Agents: map[string]route.Agent{"coder": {Kind: route.KindACP, Preset: "daemon-test", Level: spec.LevelL3}},
		Stages: map[spec.Purpose]route.StageRoute{spec.PurposeExecTurn: {Default: "coder"}}}
	worker := queue.NewWorker(store, nil, nil, queue.NewCircuitBreaker(), nil,
		queue.WorkerOptions{Routes: routes, ACP: runtime, Canceller: deps.canceller, MaxRetries: 3})
	daemon := queue.NewDaemon(store, worker, nil, queue.NewCircuitBreaker(), nil, queue.DaemonOptions{MaxWorkers: workers, Wake: deps.wake,
		TaskInterval: time.Hour, MaxTaskInterval: time.Hour, TaskDeadline: time.Minute, Probe: queue.StaticPIDProbe{PIDs: []int{os.Getpid()}}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("daemon: %v", err)
		}
		server.Close()
		_ = base.Close()
		delete(acp.Presets, "daemon-test")
	})
	return store, deps, agents
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// B-138: a person who moves a running task to READY ends its run, and the run
// the daemon then starts goes on. Real store, registry, service and agent process.
func TestMovingARunningTaskToReadyRestartsIt(t *testing.T) {
	ctx := context.Background()
	store, deps, agents := startTestDaemon(t, 4)
	_, tasks, err := deps.project.MaterializePlan(ctx, models.DraftPlan{ProjectName: "restart", StartEmptyWorkspace: true, Tasks: []models.DraftTask{
		{Title: fakeagent.Script(fakeagent.Step{SleepMS: 60_000}), Description: "hang"}}})
	if err != nil {
		t.Fatal(err)
	}

	svc := services.NewTaskService(store, nil)
	svc.Canceller = deps.canceller
	id := tasks[0].ID
	for run := 1; run <= 3; run++ {
		eventually(t, "the run's agent", func() bool { return len(agents.runs()) == run })
		if _, err := svc.UpdateTaskState(ctx, id, models.TaskStateReady); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the last run's agent", func() bool { return len(agents.runs()) == 4 })
	eventually(t, "the stopped agents to end", func() bool { r := agents.runs(); return r[0] && r[1] && r[2] })
	time.Sleep(100 * time.Millisecond) // the stopped runs settle
	if r := agents.runs(); len(r) != 4 || r[3] {
		t.Fatalf("killed agents = %v, want the last of 4 left running", r)
	}
	got, err := store.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != models.TaskStateRunning || got.RunID != 4 || got.RetryCount != 0 {
		t.Fatalf("task = %s run %d with %d retries, want RUNNING run 4 with 0", got.State, got.RunID, got.RetryCount)
	}
}

// T-089: a dependent task starts when its parent ends, not at the next poll. With
// one worker the parent still holds the only slot when its child becomes READY.
func TestADependentTaskStartsWithoutAPoll(t *testing.T) {
	report := func(summary string) string {
		return fakeagent.Script(fakeagent.Step{Tool: &fakeagent.Tool{Name: "report_outcome", Args: map[string]any{
			"outcome": "completed", "summary": summary, "result": map[string]any{"summary": summary}}}})
	}
	for name, workers := range map[string]int{"one worker": 1, "four workers": 4} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store, deps, _ := startTestDaemon(t, workers)
			_, tasks, err := deps.project.MaterializePlan(ctx, models.DraftPlan{ProjectName: "chain", StartEmptyWorkspace: true, Tasks: []models.DraftTask{
				{TempID: "a", Title: report("A")}, {TempID: "b", Title: report("B"), DependsOn: []string{"a"}}}})
			if err != nil {
				t.Fatal(err)
			}
			for i, what := range []string{"the first task", "the dependent task"} {
				eventually(t, what+" to complete", func() bool {
					got, err := store.GetTask(ctx, tasks[i].ID)
					return err == nil && got.State == models.TaskStateCompleted
				})
			}
		})
	}
}
