package worker

import (
	"encoding/json"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
)

// rowsSeen reads a timeline of {kind, call id, summary} rows.
func rowsSeen(t *testing.T, rows ...[3]string) evalSeen {
	t.Helper()
	var events []models.Event
	for _, row := range rows {
		payload, err := json.Marshal(TimelineEvent{Kind: row[0], CorrelationID: row[1], Summary: row[2]})
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, models.Event{Type: models.EventTypeTimeline, Payload: string(payload)})
	}
	return readSeen(t, events)
}

// One request agentd saw says nothing about work it may not have seen.
func TestConformancePermissionsNeedCompleteEvidence(t *testing.T) {
	t.Parallel()
	asked, write := [3]string{"permission", "c1", "bash allowed"}, [3]string{"permission", "c1", "write allowed"}
	for name, tc := range map[string]struct {
		rows    [][3]string
		changed []string
		want    string
	}{
		"a command that asked":              {[][3]string{asked}, nil, "holds"},
		"a write that asked":                {[][3]string{write}, []string{"a.md"}, "holds"},
		"a file no write asked for":         {[][3]string{asked}, []string{"a.md"}, notExercised},
		"more files than writes":            {[][3]string{write}, []string{"a.md", "b.md"}, notExercised},
		"a cut timeline":                    {[][3]string{asked, {"truncated", "", ""}}, nil, notExercised},
		"a failed command that did not ask": {[][3]string{asked, {"tool_call", "c2", "sh [execute] pending {}"}, {"tool_update", "c2", "failed null"}}, nil, notExercised},
		"a refused command":                 {[][3]string{{"tool_call", "c1", "sh [execute] pending {}"}, {"permission", "c1", "bash denied: no"}, {"tool_update", "c1", "failed null"}}, nil, "holds"},
	} {
		t.Run(name, func(t *testing.T) {
			run := evalResult{rounds: 1, seen: rowsSeen(t, tc.rows...), checked: evalChecked{changed: tc.changed}}
			wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"Permission prompts": tc.want})
		})
	}
}

func TestConformanceCountsOnlyCompletedOwnCalls(t *testing.T) {
	t.Parallel()
	call := [3]string{"tool_call", "c1", "agentd_report_outcome [other] pending {}"}
	for status, want := range map[string]string{"failed": "fails", "completed": "holds"} {
		run := evalResult{rounds: 1, seen: rowsSeen(t, call, [3]string{"tool_update", "c1", status + " null"})}
		wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"agentd's MCP server": want})
	}
}

// An agent may ask with no tool_call row and end with no tokens.
func TestConformanceCountsAPermissionRequestAsAnAnswer(t *testing.T) {
	t.Parallel()
	run := evalResult{stoppedOn: "bash denied: no", seen: rowsSeen(t, [3]string{"permission", "", "bash denied: no"})}
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"Binary": "holds", "Permission prompts": "holds"})
}

func TestConformanceUsageNeedsEveryFinishedCall(t *testing.T) {
	t.Parallel()
	run := evalResult{state: models.TaskStateCompleted, records: []spec.CallRecord{{Outcome: spec.OutcomeOK, Tokens: 9}, {Outcome: spec.OutcomeOK}}}
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"Usage": "fails"})
}

// With both ways out declared, an answer does not say which one carried it.
func TestConformanceTellsEgressFromTheModelEndpoint(t *testing.T) {
	t.Parallel()
	run := evalResult{rounds: 1}
	for name, tc := range map[string]struct {
		preset           acp.Preset
		egress, endpoint string
	}{
		"egress alone":   {acp.Preset{Allow: []string{"m.test:443"}}, "holds", notExercised},
		"endpoint alone": {acp.Preset{Endpoint: "127.0.0.1:8080"}, notExercised, "holds"},
		"both":           {acp.Preset{Allow: []string{"m.test:443"}, Endpoint: "127.0.0.1:8080"}, notExercised, notExercised},
	} {
		t.Run(name, func(t *testing.T) {
			wantRows(t, conformanceReport("a", tc.preset, []evalResult{run}), map[string]string{"Egress": tc.egress, "Model endpoint": tc.endpoint})
		})
	}
}
