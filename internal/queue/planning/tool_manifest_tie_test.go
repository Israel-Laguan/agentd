package planning

import (
	"testing"

	"agentd/internal/models"
)

func TestTaskClassifier_TieFallsBackToFullAgent(t *testing.T) {
	t.Parallel()
	c := NewTaskClassifier(0)
	got := c.Classify(models.Task{Title: "Summarize and implement"})
	if s := got.Scores; s[TaskTypeSummarize] != s[TaskTypeCodeGen] || s[TaskTypeSummarize] == 0 {
		t.Fatalf("fixture is not a tie: %v", s)
	}
	if got.Type != TaskTypeFullAgent {
		t.Fatalf("Type = %q, want %q on a tie", got.Type, TaskTypeFullAgent)
	}
}
