//go:build live

package worker

// Agent evaluation (T-065): the tasks under testdata/eval on a real agent in
// its egress jail, through the worker's execution seam. Every workspace is
// checked on the host; the agent's report is never the evidence. Never in CI:
// every run is a real model call. Ask the owner before each run, and use a free
// model. Run it with make eval-agents AGENT=opencode, which sets
//
//	AGENTD_LIVE_ACP=opencode,cline      agents to run
//	AGENTD_LIVE_MODEL_OPENCODE=...      a free model (default below); _CLINE likewise
//	AGENTD_LIVE_TASKS=small,multi       tasks to run (default: all)
//	AGENTD_LIVE_RUNS=3                  runs per task
//	AGENTD_LIVE_DELAY=8s                pause between runs (provider rate limits)

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentd/internal/models"
	"agentd/internal/testutil"
)

var liveModels = map[string]string{
	"opencode": "opencode/deepseek-v4.1-flash-free",
	"cline":    "nvidia/nemotron-3-ultra-550b-a55b:free",
}

// TestLiveAgentEvaluation prints the results table. A failed task is a
// measurement, not a test failure; the test fails when an agent was never
// measured, or left a daemon behind.
func TestLiveAgentEvaluation(t *testing.T) {
	agents := liveList("AGENTD_LIVE_ACP")
	if len(agents) == 0 {
		t.Skip("set AGENTD_LIVE_ACP=opencode,cline")
	}
	for _, tool := range []string{"bwrap", "pgrep"} { // the jail, and the daemon leak check
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is required: %v", tool, err)
		}
	}
	daemons := clineHubDaemons()
	// The hub daemon starts inside the jail and must die with its PID namespace.
	defer func() {
		if left := clineHubDaemons(); left > daemons {
			t.Errorf("%d cline hub daemons on the host after the runs, %d before", left, daemons)
		}
	}()
	runs, err := strconv.Atoi(envDefault("AGENTD_LIVE_RUNS", "3"))
	if err != nil || runs < 1 {
		t.Fatalf("AGENTD_LIVE_RUNS=%q is not a positive number", os.Getenv("AGENTD_LIVE_RUNS"))
	}
	delay, err := time.ParseDuration(envDefault("AGENTD_LIVE_DELAY", "0"))
	if err != nil {
		t.Fatalf("AGENTD_LIVE_DELAY=%q is not a duration: %v", os.Getenv("AGENTD_LIVE_DELAY"), err)
	}
	var results []evalResult
	measured := map[string]bool{}
	for _, task := range loadEvalTasks(t, liveList("AGENTD_LIVE_TASKS")) {
		for i := range runs {
			for _, agent := range agents {
				r := runEval(t, agent, task, i+1, liveSide(agent, envDefault("AGENTD_LIVE_MODEL_"+strings.ToUpper(agent), liveModels[agent])))
				if len(r.records) > r.failedCalls() {
					measured[agent] = true
				}
				if !r.passed { // logged as it happens, so a stopped run keeps its evidence
					t.Logf("%s %s run %d did not pass: %+v", agent, task.name, i+1, r)
				}
				results = append(results, r)
				time.Sleep(delay)
			}
		}
	}
	t.Log("\n" + evalTable(results))
	for _, agent := range agents {
		if !measured[agent] {
			t.Errorf("%s: no call succeeded, so nothing was measured", agent)
		}
	}
}

// liveSide runs preset jailed, with its calls recorded as ai_calls records.
func liveSide(preset, model string) evalSide {
	return func(t *testing.T, store *testutil.FakeKanbanStore, workspace string, sink models.EventSink) (*Worker, *recordSink) {
		t.Helper()
		records, routes, ex := &recordSink{}, evalRoutes(preset, model), goCheckExecutor(t, workspace)
		rt, err := NewACPRuntime(routes, ex, os.Args[0], records)
		if err != nil {
			t.Fatal(err)
		}
		return NewWorker(store, nil, ex, nil, sink, evalOptions(routes, rt)), records
	}
}

// clineHubDaemons counts cline hub daemons on the host. The bracket keeps
// pgrep from matching its own command line (docs/acp-agents.md pitfalls); pgrep
// exits 1 when nothing matches, so an error here means no daemon was found.
func clineHubDaemons() int {
	out, err := exec.Command("pgrep", "-f", "cline-hub-daemo[n]").Output()
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(out)))
}

func liveList(name string) []string {
	var out []string
	for _, item := range strings.Split(os.Getenv(name), ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func envDefault(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
