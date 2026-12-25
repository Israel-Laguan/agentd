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
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/kanban"
	agentmcp "agentd/internal/mcp"
	"agentd/internal/models"
	"agentd/internal/queue"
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

// startTestDaemon runs a daemon with the fake ACP agent on store until the test ends.
func startTestDaemon(t *testing.T, store models.KanbanStore, registry *queue.CancelRegistry, agents *agentLog, opts queue.DaemonOptions) {
	t.Helper()
	acp.Presets["daemon-test"] = acp.Preset{Command: os.Args[0], Home: func(acp.Launch) ([]string, error) {
		return []string{os.Args[0], fakeagent.Arg}, nil
	}}
	sessions := &agentmcp.SessionMux{}
	server := httptest.NewServer(sessions)
	runtime := &queue.ACPRuntime{Sessions: sessions, MCPURL: server.URL, Start: func([]string, string, string) (queue.ACPRun, error) {
		home, err := os.MkdirTemp("", "agentd-acp-home")
		return queue.ACPRun{Home: home, Command: agents.command, Close: func() { _ = os.RemoveAll(home) }}, err
	}}
	routes := route.Table{Agents: map[string]route.Agent{"coder": {Kind: route.KindACP, Preset: "daemon-test", Level: spec.LevelL3}},
		Stages: map[spec.Purpose]route.StageRoute{spec.PurposeExecTurn: {Default: "coder"}}}
	worker := queue.NewWorker(store, nil, nil, queue.NewCircuitBreaker(), nil,
		queue.WorkerOptions{Routes: routes, ACP: runtime, Canceller: registry, MaxRetries: 3})
	opts.TaskDeadline, opts.Probe = time.Minute, queue.StaticPIDProbe{PIDs: []int{os.Getpid()}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- queue.NewDaemon(store, worker, nil, queue.NewCircuitBreaker(), nil, opts).Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("daemon: %v", err)
		}
		server.Close()
		delete(acp.Presets, "daemon-test")
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// B-138: a person who moves a running task to READY ends its run, and the run
// the daemon then starts goes on. Real store, registry, service and agent process.
func TestMovingARunningTaskToReadyRestartsIt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	base, err := kanban.OpenStore(filepath.Join(dir, "agentd.db"), filepath.Join(dir, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	if err := base.UpsertAgentProfile(ctx, models.AgentProfile{ID: "default", Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	registry, agents := queue.NewCancelRegistry(), &agentLog{}
	store := base.WithCanceller(registry)
	_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "restart", Tasks: []models.DraftTask{
		{Title: fakeagent.Script(fakeagent.Step{SleepMS: 60_000}), Description: "hang"}}})
	if err != nil {
		t.Fatal(err)
	}
	startTestDaemon(t, store, registry, agents, queue.DaemonOptions{MaxWorkers: 4, TaskInterval: 5 * time.Millisecond, MaxTaskInterval: 5 * time.Millisecond})

	svc := services.NewTaskService(store, nil)
	svc.Canceller = registry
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
