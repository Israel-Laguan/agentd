package worker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentd/internal/models"
	"agentd/internal/sandbox"
)

// jailedSandbox answers every command from the jail, with one exit code.
type jailedSandbox struct{ exit int }

func (s jailedSandbox) Execute(context.Context, sandbox.Payload) (sandbox.Result, error) {
	return sandbox.Result{Success: s.exit == 0, ExitCode: s.exit, Backend: sandbox.BackendBubblewrap}, nil
}

// B-144: the timeline and the failure event say what ran a task's golden checks.
func TestGoldenCheckResultNamesTheSandboxBackend(t *testing.T) {
	t.Parallel()
	for name, exit := range map[string]int{"passed": 0, "failed": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store, task, _, _ := acpDraftTask(t, models.DraftTask{Title: "work", SuccessCriteria: []string{"it works"},
				GoldenCriteria: []models.GoldenCriterion{{Criterion: "it works", CheckCommand: "true"}}})
			sink := &mockEventSink{}
			w := NewWorker(store, nil, jailedSandbox{exit}, nil, sink, WorkerOptions{})
			w.checkGoldenCriteria(context.Background(), task)

			var row TimelineEvent
			for _, e := range sink.events {
				if e.Type == models.EventTypeTimeline && strings.Contains(e.Payload, `"golden"`) {
					if err := json.Unmarshal([]byte(e.Payload), &row); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !strings.Contains(row.Summary, "sandbox: bubblewrap") {
				t.Errorf("timeline row = %q, want the backend named", row.Summary)
			}
			events, err := store.ListEventsByTask(context.Background(), task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := lastGoldenEventBackend(events); exit != 0 && got != sandbox.BackendBubblewrap {
				t.Errorf("GOLDEN_CHECK_FAILURE backend = %q, want bubblewrap", got)
			}
		})
	}
}

func lastGoldenEventBackend(events []models.Event) string {
	var payload struct {
		Backend string `json:"backend"`
	}
	for _, e := range events {
		if e.Type == goldenEventType {
			_ = json.Unmarshal([]byte(e.Payload), &payload)
		}
	}
	return payload.Backend
}
