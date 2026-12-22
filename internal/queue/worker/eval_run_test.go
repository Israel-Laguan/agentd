package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentd/internal/agent/acp"
	agenthooks "agentd/internal/agent/hooks"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/testutil"
)

// evalResult is one run of one task on one agent (T-065).
type evalResult struct {
	agent, task string
	run         int
	state       models.TaskState
	passed      bool
	checked     evalChecked
	// records are the calls as agentd writes them to ai_calls.
	records   []spec.CallRecord
	rounds    int  // tool calls the agent reported
	refused   int  // of those it asked for, the ones agentd refused
	truncated bool // the timeline was cut, so rounds and refused are minimums
	latency   time.Duration
	events    []string // the worker's last events, for a failed run
	ambiguous bool     // the task names no answer
	stoppedOn string   // the refused command the agent ended its turn on
	seen      evalSeen // what the timeline shows, for the conformance report
}

// evalSide builds a worker that runs exec.turn on the agent under evaluation,
// with the recorder its calls go to. root holds the task's workspace.
type evalSide func(t *testing.T, store *testutil.FakeKanbanStore, root string, sink models.EventSink) (*Worker, *recordSink)

// evalRoutes sends exec.turn to one acp agent.
func evalRoutes(preset, model string) route.Table {
	return route.Table{
		Agents: map[string]route.Agent{"coder": {Kind: route.KindACP, Preset: preset, Model: model, Level: spec.LevelL3}},
		Stages: map[spec.Purpose]route.StageRoute{spec.PurposeExecTurn: {Default: "coder"}},
	}
}

// nobodyApproves answers the approval gate of an unattended run. It refuses
// with a reason, so an agent that can go on uses an allowed command instead of
// the task waiting for a person. opencode cannot: it ends its turn.
type nobodyApproves struct{ sink *recordSink }

func (n nobodyApproves) RequestApproval(_ context.Context, req ApprovalRequest) (ApprovalResponse, error) {
	var args struct{ Command string }
	_ = json.Unmarshal([]byte(req.Arguments), &args)
	n.sink.mu.Lock()
	defer n.sink.mu.Unlock()
	n.sink.refused = append(n.sink.refused, args.Command)
	return ApprovalResponse{Reason: "this command is not on agentd's allowlist, and nobody is here to approve it"}, nil
}

// evalOptions are the worker's options for a run: a shell command runs only if
// the command policy allows it unasked (T-062). Reads and edits stay in the
// jail's workspace, and the driver refuses every kind it has no tool name for.
func evalOptions(routes route.Table, rt *ACPRuntime, sink *recordSink) WorkerOptions {
	hooks := agenthooks.NewHookChain()
	hooks.RegisterPre(ApprovalGateHook([]string{agenthooks.ToolNameBash}, nobodyApproves{sink}, 0))
	return WorkerOptions{Routes: routes, ACP: rt, Hooks: hooks}
}

// runEval seeds a workspace, runs task on side's agent through the worker's
// execution seam, and checks the workspace on the host.
func runEval(t *testing.T, agent string, task evalTask, run int, side evalSide) evalResult {
	t.Helper()
	store, running, project, profile := acpDraftTask(t, models.DraftTask{Title: task.Title, Description: task.Description,
		SuccessCriteria: task.Criteria, RequiresWorkspaceChange: !task.Ambiguous, RequiresWorkspaceChangeSet: true})
	writeEvalFiles(t, project.WorkspacePath, task.seed)
	sink := &mockEventSink{}
	w, records := side(t, store, project.WorkspacePath, sink)
	defer func() { _ = w.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	started := time.Now()
	w.dispatchProcess(ctx, running, project, profile)
	r := evalResult{ambiguous: task.Ambiguous, agent: agent, task: task.name, run: run, latency: time.Since(started), records: records.all()}
	got, err := store.GetTask(context.Background(), running.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.state = got.State
	r.rounds, r.refused, r.truncated = countToolCalls(t, sink.events)
	r.seen = readSeen(t, sink.events)
	for _, ev := range sink.events[max(0, len(sink.events)-3):] {
		r.events = append(r.events, string(ev.Type)+": "+truncate(ev.Payload, 300))
	}
	if slices.ContainsFunc(sink.events, func(ev models.Event) bool { return strings.Contains(ev.Payload, acp.ErrPermissionRefused.Error()) }) && len(records.refused) > 0 {
		r.stoppedOn = records.refused[len(records.refused)-1]
	}
	children, err := store.ListChildTasks(context.Background(), running.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.checked = checkEvalWorkspace(t, project.WorkspacePath, task)
	r.checked.asked = findPendingClarificationSubtask(children) != nil
	r.passed = evalPassed(task, r.state, r.checked)
	return r
}

// countToolCalls reads the run's timeline: the tool calls the agent reported,
// the ones agentd refused, and whether the timeline was cut before its end.
func countToolCalls(t *testing.T, events []models.Event) (calls, refused int, truncated bool) {
	t.Helper()
	for _, row := range timelineRows(t, events) {
		switch {
		case row.Kind == "truncated":
			truncated = true
		case row.Kind == "tool_call":
			calls++
		case row.Kind == "permission" && strings.Contains(row.Summary, " denied: "):
			refused++
		}
	}
	return calls, refused, truncated
}

// tokens is what the run cost, or "unknown": an agent that reports no usage
// (cline) must never read as free.
func (r evalResult) tokens() string {
	total := 0
	for _, rec := range r.records {
		if strings.HasSuffix(rec.Model, noUsageMarker) || rec.Tokens == 0 {
			return "unknown"
		}
		total += rec.Tokens
	}
	if total == 0 {
		return "unknown"
	}
	return strconv.Itoa(total)
}

func (r evalResult) failedCalls() int {
	n := 0
	for _, rec := range r.records {
		if rec.Outcome != spec.OutcomeOK {
			n++
		}
	}
	return n
}

// evalTable is the results as Markdown: the pass rate per agent and task, in
// the order they first ran, then every run.
func evalTable(results []evalResult) string {
	type cell struct{ agent, task string }
	type tally struct{ passed, runs, failedCalls int }
	var order []cell
	tallies := map[cell]*tally{}
	var runs strings.Builder
	for _, r := range results {
		key := cell{r.agent, r.task}
		if tallies[key] == nil {
			tallies[key] = &tally{}
			order = append(order, key)
		}
		sum := tallies[key]
		sum.runs++
		sum.failedCalls += r.failedCalls()
		if r.passed {
			sum.passed++
		}
		atLeast := ""
		if r.truncated {
			atLeast = "+"
		}
		fmt.Fprintf(&runs, "| %s | %s | %d | %t | %s | %t | %t | %s | %s | %s | %d%s | %d%s | %s | %s |\n", r.agent, r.task, r.run, r.passed, r.state,
			r.checked.goTest, r.checked.behavior, strings.Join(r.checked.lost, " "), strings.Join(r.checked.missed, ", "), strings.Join(r.checked.changed, " "),
			r.rounds, atLeast, r.refused, atLeast, r.tokens(), r.latency.Round(time.Second))
	}
	var b strings.Builder
	b.WriteString("| Agent | Task | Passed | Failed calls |\n| --- | --- | --- | --- |\n")
	for _, key := range order {
		fmt.Fprintf(&b, "| %s | %s | %d/%d | %d |\n", key.agent, key.task, tallies[key].passed, tallies[key].runs, tallies[key].failedCalls)
	}
	b.WriteString("\n| Agent | Task | Run | Pass | State | go test | Behavior | Seed functions lost | Not done | Files changed | Rounds | Refused | Tokens | Wall time |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	return b.String() + runs.String()
}
