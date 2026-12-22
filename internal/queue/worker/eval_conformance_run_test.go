package worker

import (
	"strings"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"

	acpsdk "github.com/coder/acp-go-sdk"
)

// edits asks for a write under field, then does it. Use it on a task that
// writes: the ambiguous one runs read-only, where every write is refused.
func edits(id, field string) []fakeagent.Step {
	return []fakeagent.Step{
		{Permission: &fakeagent.Permission{CallID: id, Title: "edit", Kind: acpsdk.ToolKindEdit, RawInput: map[string]any{field: "notes.md", "content": "x"}}},
		{Touch: "notes.md", Content: "x"},
	}
}

func finished(steps ...fakeagent.Step) []fakeagent.Step {
	return append(steps, fakeagent.Step{Usage: &acpsdk.Usage{TotalTokens: 9}}, report(map[string]any{"summary": "done"}))
}

// wantRows checks rows of a report by the quirk's name.
func wantRows(t *testing.T, report string, want map[string]string) {
	t.Helper()
	for quirk, verdict := range want {
		if !strings.Contains(report, "| "+quirk+" | "+verdict+" |") {
			t.Errorf("%s is not %q in:\n%s", quirk, verdict, report)
		}
	}
}

func TestConformanceOfACleanRun(t *testing.T) {
	t.Parallel()
	runs := []evalResult{
		runScripted(t, "strict", "small", finished(edits("w1", "path")...)...),
		runScripted(t, "strict", "ambiguous", fakeagent.Step{Tool: &fakeagent.Tool{Name: "ask_human", Args: map[string]any{"question": "Which format?"}}}),
	}
	report := conformanceReport("strict", acp.Presets["strict"], runs)
	wantRows(t, report, map[string]string{
		"Binary": "holds", "Egress": "holds", "Permission prompts": "holds", "agentd's MCP server": "holds",
		"Tool names": "holds", "Edit arguments": "holds", "Usage": "holds",
		"Rules file":  "holds",
		"Login":       notExercised,
		"Model":       notExercised,
		"Cold start":  notExercised,
		"Self-update": notExercised, "Quota errors": notExercised, "Background process": notExercised, "Model endpoint": notExercised,
	})
}

// An agent that changes files without asking never reaches the hooks.
func TestConformanceFailsAnAgentThatDoesNotAsk(t *testing.T) {
	t.Parallel()
	run := runScripted(t, "strict", "ambiguous", finished(fakeagent.Step{Touch: "notes.md", Content: "x", Did: acpsdk.ToolKindEdit})...)
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"Permission prompts": "fails", "Edit arguments": notExercised})
	silent := runScripted(t, "strict", "ambiguous", finished(fakeagent.Step{Touch: "notes.md", Content: "x"})...)
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{silent}), map[string]string{"Permission prompts": "fails"})
}

func TestConformanceFailsAnUnknownPathField(t *testing.T) {
	t.Parallel()
	run := runScripted(t, "strict", "small", finished(edits("w1", "destination")[0])...)
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{run}), map[string]string{"Edit arguments": "fails", "Permission prompts": "holds"})
}

// A row with no evidence never reads as passing: not for a run that asked for
// nothing, not for a built-in agent whose paths agentd does not require, and
// not when no call succeeded.
func TestConformanceNeverPassesWhatNoRunExercised(t *testing.T) {
	t.Parallel()
	idle := runScripted(t, "strict", "ambiguous", finished()...)
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{idle}), map[string]string{"Permission prompts": notExercised, "Edit arguments": notExercised})
	builtin := runScripted(t, "fake", "small", finished(edits("w1", "destination")[0])...)
	wantRows(t, conformanceReport("fake", acp.Presets["fake"], []evalResult{builtin}), map[string]string{"Edit arguments": notExercised})
	dead := runScripted(t, "strict", "ambiguous", fakeagent.Step{Error: "no login"})
	guessed := conformanceReport("strict", acp.Presets["strict"], []evalResult{idle})
	wantRows(t, guessed, map[string]string{"Rules file": "fails"})
	report := conformanceReport("strict", acp.Presets["strict"], []evalResult{dead})
	wantRows(t, report, map[string]string{"Binary": "fails", "Usage": notExercised, "Rules file": notExercised, "agentd's MCP server": notExercised})
	if strings.Contains(report, "| holds |") {
		t.Errorf("a row holds with no successful call:\n%s", report)
	}
}

func TestConformanceChecksUsageAgainstTheAdapter(t *testing.T) {
	t.Parallel()
	mute := runScripted(t, "strict", "ambiguous", report(map[string]any{"summary": "done"}))
	wantRows(t, conformanceReport("strict", acp.Presets["strict"], []evalResult{mute}), map[string]string{"Usage": "fails"})
	quiet := runScripted(t, "quiet", "ambiguous", report(map[string]any{"summary": "done"}))
	wantRows(t, conformanceReport("quiet", acp.Presets["quiet"], []evalResult{quiet}), map[string]string{"Usage": "holds"})
}

// opencode ends its turn when agentd refuses a command, so such a run says
// nothing about the tools it never got to (seen live, 2026-12-22).
func TestConformanceDoesNotBlameAnAgentForAgentdsStop(t *testing.T) {
	t.Parallel()
	stopped := runScripted(t, "strict", "ambiguous", fakeagent.Step{Usage: &acpsdk.Usage{TotalTokens: 9}},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindExecute, RawInput: map[string]any{"command": "npm install left-pad"}}},
		fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	report := conformanceReport("strict", acp.Presets["strict"], []evalResult{stopped})
	wantRows(t, report, map[string]string{"agentd's MCP server": notExercised, "Rules file": notExercised, "Permission prompts": "holds"})
	if !strings.Contains(report, "1 ended on a refusal: `bash denied: package installs are not allowed`") {
		t.Errorf("the report does not name the refusal:\n%s", report)
	}
}
