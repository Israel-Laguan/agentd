package worker

import (
	"testing"

	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
)

// A task the plan never classified has no requires_workspace_change fact, so a
// rule conditioned on false must not match it (nil means unset; T-076, PR 194
// review). Rows from before the classified column keep their true value.
func TestUnclassifiedTaskSkipsAFalseConditionedRule(t *testing.T) {
	no := false
	routes := route.Table{
		Agents: map[string]route.Agent{
			"writer": {Kind: route.KindACP, Preset: "fake", Level: spec.LevelL3},
			"reader": {Kind: route.KindACP, Preset: "fake", Level: spec.LevelL3},
		},
		Stages: map[spec.Purpose]route.StageRoute{
			spec.PurposeExecTurn: {Default: "writer", Rules: []route.Rule{
				{Match: route.Match{RequiresWorkspaceChange: &no}, Use: "reader"},
			}},
		},
	}
	w := NewWorker(nil, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{Routes: routes})
	for _, tc := range []struct {
		name                 string
		requires, classified bool
		want                 string
	}{
		{"unclassified", false, false, "writer"},
		{"explicit false", false, true, "reader"},
		{"explicit true", true, true, "writer"},
		{"pre-v30 true", true, false, "writer"},
	} {
		task := models.Task{RequiresWorkspaceChange: tc.requires, RequiresWorkspaceChangeClassified: tc.classified}
		if got := w.resolveExecutionRoute(task); got.route.Agent != tc.want {
			t.Errorf("%s: exec.turn agent = %q, want %q", tc.name, got.route.Agent, tc.want)
		}
	}
}
