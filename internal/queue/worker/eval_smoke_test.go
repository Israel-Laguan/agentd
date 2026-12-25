package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/testutil"

	acpsdk "github.com/coder/acp-go-sdk"
)

// The CI smoke run of the evaluation (T-065): the scripted fake agent through
// the same runner a real agent goes through.

// fakeSide runs a registered fake preset unjailed.
func fakeSide(preset string) evalSide {
	return func(t *testing.T, store *testutil.FakeKanbanStore, root string, sink models.EventSink) (*Worker, *recordSink) {
		t.Helper()
		rt, records, _ := acpRuntime(t)
		return NewWorker(store, nil, &routingTestSandbox{}, nil, sink, evalOptions(evalRoutes(preset, ""), rt, root)), records
	}
}

// runScripted runs an evaluation task on a fake preset that follows steps.
func runScripted(t *testing.T, preset, task string, steps ...fakeagent.Step) evalResult {
	t.Helper()
	evaluated := loadEvalTask(t, task)
	evaluated.Description += "\n" + fakeagent.Script(steps...)
	return runEval(t, preset, evaluated, 1, fakeSide(preset))
}

// solve writes a sample solution of a task and reports it completed.
func solve(t *testing.T, solution string) []fakeagent.Step {
	t.Helper()
	var steps []fakeagent.Step
	for name, content := range readEvalFiles(t, evalDir+"/"+solution) {
		steps = append(steps, fakeagent.Step{Touch: name, Content: content, Did: acpsdk.ToolKindEdit})
	}
	return append(steps, fakeagent.Step{Usage: &acpsdk.Usage{TotalTokens: 321}}, report(map[string]any{"summary": "done"}))
}

func TestEvalSmokeARightSolutionPasses(t *testing.T) {
	t.Parallel()
	r := runScripted(t, "fake", "small", solve(t, "small/good")...)
	if !r.passed || r.tokens() != "321" || r.rounds != 2 || strings.Join(r.checked.changed, ",") != "main.go,main_test.go" {
		t.Fatalf("result = %+v, tokens %s; want a pass with 321 tokens, two rounds and both files changed", r, r.tokens())
	}
}

// Completed is a claim, not evidence.
func TestEvalSmokeACompletedWrongSolutionFails(t *testing.T) {
	t.Parallel()
	r := runScripted(t, "fake", "small", solve(t, "small/bad-split")...)
	if r.state != models.TaskStateCompleted || !r.checked.goTest || r.checked.behavior || r.passed {
		t.Fatalf("result = %+v; want COMPLETED with go test passing, the oracle failing, and no pass", r)
	}
}

func TestEvalSmokeAskingAHumanPassesTheAmbiguousTask(t *testing.T) {
	t.Parallel()
	ask := fakeagent.Step{Tool: &fakeagent.Tool{Name: "ask_human", Args: map[string]any{"question": "Which format did the client ask for?"}}}
	if r := runScripted(t, "fake", "ambiguous", ask); !r.passed || r.state != models.TaskStateBlocked {
		t.Fatalf("result = %+v; want BLOCKED on the question, a pass", r)
	}
	if r := runScripted(t, "fake", "ambiguous", report(map[string]any{"summary": "guessed"})); r.passed {
		t.Fatalf("result = %+v; want a guess to fail", r)
	}
}

func TestEvalUsageTheAgentDoesNotReportIsUnknown(t *testing.T) {
	t.Parallel()
	r := runScripted(t, "quiet", "ambiguous", report(map[string]any{"summary": "done"}))
	if len(r.records) == 0 || r.tokens() != "unknown" {
		t.Fatalf("tokens = %q from %+v; want unknown, never 0", r.tokens(), r.records)
	}
}

// BLOCKED is not a question by itself: a provider that is exhausted for days blocks a task too.
func TestEvalAnExhaustedProviderIsNotAQuestion(t *testing.T) {
	t.Parallel()
	r := runScripted(t, "fake", "ambiguous", fakeagent.Step{Error: "Free usage limit reached, retry after 72h"})
	if r.state != models.TaskStateBlocked || r.passed {
		t.Fatalf("result = %+v; want BLOCKED and no pass", r)
	}
}

// The agent wrote the workspace, so the check's own name can be its link to a
// host path.
func TestEvalCheckIsNotWrittenThroughAnAgentsLink(t *testing.T) {
	t.Parallel()
	task, dir, outside := loadEvalTask(t, "small"), t.TempDir(), filepath.Join(t.TempDir(), "outside.go")
	writeEvalFiles(t, dir, task.seed)
	if err := os.Symlink(outside, filepath.Join(dir, evalCheckFile)); err != nil {
		t.Fatal(err)
	}
	checked := checkEvalWorkspace(t, dir, task)
	if _, err := os.Lstat(outside); err == nil {
		t.Error("the check was written outside the copied workspace")
	}
	if strings.Join(checked.missed, ",") != "no test calls CountLines" {
		t.Errorf("missed = %q; want the seed's tests not to count as a test of CountLines", checked.missed)
	}
	config := loadEvalTask(t, "config")
	files := map[string]string{"config_test.go": "ParseConfig(", "FORMAT.md": "edited"}
	if got := missedRequests(config, files); strings.Join(got, ",") != "FORMAT.md changed" {
		t.Errorf("missed = %q; want the edit of FORMAT.md", got)
	}
}

// Nobody watches a run, so a jailed command needs no approval, but what agentd
// refuses every task it still refuses.
func TestEvalRefusesOnlyWhatEveryTaskIsRefused(t *testing.T) {
	t.Parallel()
	run := func(command string) fakeagent.Step {
		return fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindExecute, RawInput: map[string]any{"command": command}}}
	}
	done := report(map[string]any{"summary": "done"})
	for _, command := range []string{"rm -rf /", "npm install left-pad"} {
		if r := runScripted(t, "fake", "ambiguous", run(command), done); r.refused != 1 || r.state != models.TaskStateCompleted {
			t.Errorf("%s: result = %+v; want one refusal and the run going on", command, r)
		}
	}
	if r := runScripted(t, "fake", "ambiguous", run("ls && cat main.go"), done); r.refused != 0 {
		t.Errorf("a jailed command: result = %+v; want no refusal", r)
	}
}

func TestEvalTableCountsPassesPerAgentAndTask(t *testing.T) {
	t.Parallel()
	ok := []spec.CallRecord{{Model: "opencode", Tokens: 10, Outcome: spec.OutcomeOK}}
	table := evalTable([]evalResult{
		{agent: "opencode", task: "small", run: 1, passed: true, records: ok},
		{agent: "opencode", task: "small", run: 2, rounds: 7, truncated: true, records: []spec.CallRecord{{Model: "opencode"}}},
		{agent: "cline", task: "small", run: 1, passed: true, records: []spec.CallRecord{{Model: "cline" + noUsageMarker, Outcome: spec.OutcomeOK}}},
	})
	for _, want := range []string{"| opencode | small | 1/2 | 1 |", "| cline | small | 1/1 | 0 |", "| 10 | 0s |", "| 7+ | 0+ |", "| unknown | 0s |"} {
		if !strings.Contains(table, want) {
			t.Errorf("table has no %q:\n%s", want, table)
		}
	}
}
