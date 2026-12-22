package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/config"
	"agentd/internal/models"
	"agentd/internal/sandbox"

	acpsdk "github.com/coder/acp-go-sdk"
)

// adapterConfig loads a config whose exec.turn agent is described by an
// adapter file alone: the fake agent, unknown to every Go preset.
func adapterConfig(t *testing.T) config.Config {
	t.Helper()
	home := t.TempDir()
	for path, text := range map[string]string{
		"adapters/third.yaml": "command: third-agent\nargs: [" + fakeagent.Arg + ", -model, \"{{model}}\"]\nenv: { MODEL_URL: \"{{model_url}}\" }\n" +
			"egress: [\"model.test:443\"]\nmodel: { reported: true, provider: acme, endpoint: \"127.0.0.1:8099\" }\ntools: { path_fields: [target] }\n",
		"config.yaml": "agents:\n  coder: { kind: acp, preset: third, model: acme/free, executable: " + os.Args[0] + " }\n" +
			"stages:\n  exec.turn:\n    default: coder\n",
	} {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(config.LoadOptions{HomeOverride: home})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// US-011: a third agent needs an adapter file and no Go change, and its calls
// still pass the task's hooks under the field names it declares.
func TestAnAdapterFileAloneRunsATask(t *testing.T) {
	cfg := adapterConfig(t)
	write := func(input map[string]any) fakeagent.Step {
		return fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindEdit, Title: "edit", RawInput: input}}
	}
	script := fakeagent.Script(write(map[string]any{"target": "a.go", "content": "x"}), write(map[string]any{"destination": "b.go", "content": "x"}),
		report(map[string]any{"summary": "ran from an adapter"}))
	store, task, project, profile := acpTask(t, script, "do the thing", true)
	rt, sink, runs := acpRuntime(t)
	rt.Adapters = cfg.Gateway.Adapters
	var argv []string
	start := rt.Start
	rt.Start = func(allow []string, executable, endpoint string) (ACPRun, error) {
		run, err := start(allow, executable, endpoint)
		command := run.Command
		run.Command = func(ctx context.Context, cwd string, args []string, readOnly bool) (*exec.Cmd, error) {
			argv = args
			return command(ctx, cwd, args, readOnly)
		}
		return run, err
	}
	events := &lockedSink{}
	w := NewWorker(store, nil, &routingTestSandbox{}, nil, events, WorkerOptions{Routes: cfg.Gateway.Routing, ACP: rt})

	w.dispatchProcess(context.Background(), task, project, profile)

	started, _ := runs.runs()
	if len(started) == 0 || started[0] != "model.test:443 "+os.Args[0]+" 127.0.0.1:8099" {
		t.Fatalf("runs = %q; want the adapter's agent, allowed its host and its model endpoint alone", started)
	}
	if !slices.Contains(argv, "MODEL_URL=http://"+sandbox.JailModelAddr) {
		t.Fatalf("argv = %q; want the model's address in the jail", argv)
	}
	if recs := sink.all(); len(recs) == 0 || recs[0].Model != "third" {
		t.Fatalf("records = %+v; want the call under the adapter's name", recs)
	}
	var verdicts []string
	for _, row := range events.timeline(t, task.ID) {
		if row.Kind == "permission" {
			verdicts = append(verdicts, row.Summary)
		}
	}
	if len(verdicts) < 2 || strings.Contains(verdicts[0], "denied") || !strings.Contains(verdicts[1], "the path is unknown") {
		t.Fatalf("permission rows = %q; want the declared field allowed and the undeclared one denied", verdicts)
	}
}

// The same agent completes a task that asks for no write.
func TestAnAdapterFileAloneCompletesATask(t *testing.T) {
	cfg := adapterConfig(t)
	store, task, project, profile := acpTask(t, fakeagent.Script(report(map[string]any{"summary": "ran from an adapter"})), "do the thing", false)
	rt, _, _ := acpRuntime(t)
	rt.Adapters = cfg.Gateway.Adapters
	w := NewWorker(store, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{Routes: cfg.Gateway.Routing, ACP: rt})
	w.dispatchProcess(context.Background(), task, project, profile)
	if got, err := store.GetTask(context.Background(), task.ID); err != nil || got.State != models.TaskStateCompleted {
		t.Fatalf("task = %+v, %v; want COMPLETED", got, err)
	}
}
