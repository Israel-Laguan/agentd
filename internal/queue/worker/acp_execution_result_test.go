package worker

import (
	"testing"

	"agentd/internal/stage"
)

// TestExecutionResultTakesPlainText: cline reports prose as the result, and
// refusing it made the agent repeat the report until it gave up (B-116).
func TestExecutionResultTakesPlainText(t *testing.T) {
	contract := stage.NewContract[acpExecution]()
	for raw, want := range map[string]string{
		`"Added CountLines and tests"`:             `{"summary":"Added CountLines and tests"}`,
		`{"summary":"Added CountLines and tests"}`: `{"summary":"Added CountLines and tests"}`,
		`"  "`: "", `{}`: "", `3`: "",
	} {
		got, err := contract.Check([]byte(raw))
		if string(got) != want || (err == nil) != (want != "") {
			t.Errorf("Check(%s) = %s, %v; want %q", raw, got, err, want)
		}
	}
}
