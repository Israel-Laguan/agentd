package worker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	agentacp "agentd/internal/agent/acp"

	acp "github.com/coder/acp-go-sdk"
)

func TestACPAttemptEvidenceCombinesToolUpdates(t *testing.T) {
	var e acpAttemptEvidence
	e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "c", Kind: acp.ToolKindExecute, Title: "test", RawInput: map[string]any{"command": "go test ./..."}}})
	failed := acp.ToolCallStatusFailed
	e.record(acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{ToolCallId: "c", Status: &failed, RawOutput: "FAIL exact output"}})
	e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "edit", Kind: acp.ToolKindEdit, Status: acp.ToolCallStatusCompleted, Locations: []acp.ToolCallLocation{{Path: "handler.go"}}}})
	// An edit cut off mid-way may have written; a pending one has not run.
	e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "cut", Kind: acp.ToolKindEdit, Status: acp.ToolCallStatusInProgress, Locations: []acp.ToolCallLocation{{Path: "store.go"}}}})
	e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "queued", Kind: acp.ToolKindEdit, Status: acp.ToolCallStatusPending, Locations: []acp.ToolCallLocation{{Path: "never.go"}}}})
	e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "c2", Kind: acp.ToolKindExecute, Status: acp.ToolCallStatusCompleted, RawInput: "make test", RawOutput: map[string]any{"exitCode": float64(2)}}})
	got := e.result()
	// The calls that never ended are listed too, and say so.
	if len(got.Failures) != 4 || !strings.Contains(got.Failures[0], "go test ./...") || !strings.Contains(got.Failures[0], "FAIL exact output") || strings.Contains(got.Failures[0], "did not finish") ||
		!strings.Contains(got.Failures[1], "did not finish") || !strings.Contains(got.Failures[2], "did not finish") || !strings.Contains(got.Failures[3], "make test") || len(got.Files) != 2 || got.Files[0] != "handler.go" || got.Files[1] != "store.go" {
		t.Fatalf("evidence = %+v", got)
	}
}

// The outputs are cline 3.0.77's and opencode 2.3.0's; both report the call completed (B-140).
func TestACPAttemptEvidenceListsAFailedCommand(t *testing.T) {
	for output, want := range map[string]int{
		`[{"query":"true","success":true},{"query":"exit 3","error":"Command exited with code 3","success":false}]`: 1,
		`[{"query":"true","result":"","success":true}]`:                                                             0,
		`{"metadata":{"status":"completed","truncated":false,"exit":3}}`:                                            1,
		`{"metadata":{"status":"completed","truncated":false,"exit":0}}`:                                            0,
	} {
		var raw any
		if err := json.Unmarshal([]byte(output), &raw); err != nil {
			t.Fatal(err)
		}
		var e acpAttemptEvidence
		e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "c", Kind: acp.ToolKindExecute, Status: acp.ToolCallStatusCompleted, RawOutput: raw}})
		if got := len(e.result().Failures); got != want {
			t.Errorf("%s: %d failures, want %d", output, got, want)
		}
	}
}

// cline names an edited file only in the call's input (B-118).
func TestACPAttemptEvidenceReadsPathsFromTheInput(t *testing.T) {
	e := acpAttemptEvidence{tools: agentacp.ToolNames{PathFields: []string{"target"}}}
	for id, input := range map[acp.ToolCallId]any{
		"a": map[string]any{"path": "main.go", "new_text": "x"},
		"b": map[string]any{"target": "added.go"},
		"c": map[string]any{"input": "*** Begin Patch\n*** Update File: patched.go\n*** End Patch"},
	} {
		e.record(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: id, Kind: acp.ToolKindEdit, Status: acp.ToolCallStatusCompleted, RawInput: input}})
	}
	got := e.result().Files
	slices.Sort(got)
	if !slices.Equal(got, []string{"added.go", "main.go", "patched.go"}) {
		t.Fatalf("files = %v, want added.go, main.go and patched.go", got)
	}
}
