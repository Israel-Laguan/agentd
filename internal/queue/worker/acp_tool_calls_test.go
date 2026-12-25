package worker

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/sandbox"
	"agentd/internal/testutil"

	acpsdk "github.com/coder/acp-go-sdk"
)

type toolCallStore struct {
	*testutil.FakeKanbanStore
	calls []models.ToolCall
}

func (s *toolCallStore) InsertToolCall(_ context.Context, c models.ToolCall) error {
	s.calls = append(s.calls, c)
	return nil
}

const toolCallSecret = "sk-0123456789abcdefghijkl"

// runToolCalls runs a task whose fake agent makes calls, with the audit log on,
// and returns the stored rows and the audit file.
func runToolCalls(t *testing.T, end []fakeagent.Step, calls ...fakeagent.ToolCall) (*toolCallStore, models.Task, string) {
	t.Helper()
	var steps []fakeagent.Step
	for i := range calls {
		steps = append(steps, fakeagent.Step{Call: &calls[i]})
	}
	fake, task, project, profile := acpTask(t, fakeagent.Script(append(steps, end...)...), "do the thing", false)
	rt, _, _ := acpRuntime(t)
	store := &toolCallStore{FakeKanbanStore: fake}
	w := NewWorker(store, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{Routes: acpRoutes(), ACP: rt})
	path := withAuditFile(t, w)
	w.dispatchProcess(context.Background(), task, project, profile)
	return store, task, path
}

func auditedToolCalls(t *testing.T, path string) []map[string]any {
	t.Helper()
	return slices.DeleteFunc(readAuditRecords(t, path), func(rec map[string]any) bool { return rec["record_type"] != "tool_dispatch" })
}

func reported() []fakeagent.Step {
	return []fakeagent.Step{report(map[string]any{"summary": "done"})}
}

// B-119: the builtin loop's post hooks wrote these rows, and left with it.
func TestACPToolCallsAreRecordedOncePerCall(t *testing.T) {
	t.Parallel()
	done, failed := acpsdk.ToolCallStatusCompleted, acpsdk.ToolCallStatusFailed
	store, task, path := runToolCalls(t, reported(),
		fakeagent.ToolCall{Kind: acpsdk.ToolKindRead, Title: "Read a.go", RawInput: map[string]any{"filePath": "a.go"}, RawOutput: "abc", Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindSearch, Title: "grep", RawInput: map[string]any{"path": "."}, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindExecute, Title: "go test", RawInput: map[string]any{"command": "go test"}, RawOutput: map[string]any{"exitCode": 1}, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindEdit, Title: "Edit b.go", RawInput: map[string]any{"filePath": "b.go"}, Status: failed},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindOther, Title: `agentd__get_context: {"a":1}`, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindFetch, Title: "Fetch a page", Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindExecute, Title: "sleep", RawInput: map[string]any{"command": "sleep 9"}},
	)
	want := []models.ToolCall{
		{Tool: "read", Path: "a.go", Status: "ok", ResultBytes: 3},
		{Tool: "search", Status: "ok"},
		{Tool: "bash", Status: "failed", ResultBytes: len(`{"exitCode":1}`)},
		{Tool: "write", Path: "b.go", Status: "failed"},
		{Tool: "agentd__get_context", Status: "ok"},
		{Tool: "fetch", Status: "ok"},
		{Tool: "bash", Status: "failed"}, // never finished
	}
	audited := auditedToolCalls(t, path)
	if len(store.calls) != len(want) || len(audited) != len(want) {
		t.Fatalf("%d rows and %d audit records, want %d of each", len(store.calls), len(audited), len(want))
	}
	for i, w := range want {
		got := store.calls[i]
		if got.CallID == "" || got.At.IsZero() {
			t.Errorf("row %d = %+v, want a call id and a time", i, got)
		}
		w.TaskID, w.CallID, w.At = task.ID, got.CallID, got.At
		if got != w {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
		rec := audited[i]
		seen := []any{rec["task_id"], rec["agent"], rec["call_id"], rec["tool_name"], rec["result_status"]}
		if !slices.Equal(seen, []any{task.ID, "coder", w.CallID, w.Tool, w.Status}) {
			t.Errorf("audit record %d = %v, want %+v", i, rec, w)
		}
	}
}

// An agent that fails before it reports still leaves its calls.
func TestACPToolCallsAreRecordedWhenTheRunFails(t *testing.T) {
	t.Parallel()
	store, _, path := runToolCalls(t, []fakeagent.Step{{Error: "boom"}},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindRead, Title: "Read a.go", RawInput: map[string]any{"filePath": "a.go"}, Status: acpsdk.ToolCallStatusCompleted})
	if len(store.calls) != 1 || len(auditedToolCalls(t, path)) != 1 {
		t.Fatalf("rows = %+v, audit = %v; want one call in each", store.calls, auditedToolCalls(t, path))
	}
}

func TestRecordedToolCallsHoldNoSecret(t *testing.T) {
	t.Parallel()
	store, _, path := runToolCalls(t, reported(), fakeagent.ToolCall{
		Kind: acpsdk.ToolKindRead, Title: "Read", Status: acpsdk.ToolCallStatusCompleted,
		RawInput: map[string]any{"filePath": "/w/" + toolCallSecret, "note": toolCallSecret}, RawOutput: toolCallSecret,
	}, fakeagent.ToolCall{Kind: acpsdk.ToolKindOther, Title: toolCallSecret, Status: acpsdk.ToolCallStatusCompleted})
	if len(store.calls) != 2 {
		t.Fatalf("rows = %+v, want 2", store.calls)
	}
	for _, c := range store.calls {
		if strings.Contains(c.Path+c.Tool, toolCallSecret) {
			t.Errorf("row %+v holds the secret", c)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), toolCallSecret) || !strings.Contains(string(data), `"args_hash"`) {
		t.Fatalf("audit file = %s; want hashed arguments and no secret", data)
	}
}

// The agent picks a call's id, so it is redacted like the tool and the path.
func TestRecordedToolCallIDHoldsNoSecret(t *testing.T) {
	t.Parallel()
	store := &toolCallStore{}
	w := &Worker{store: store, sandboxScrubber: sandbox.NewScrubber(nil)}
	w.recordToolCall(context.Background(), models.Task{BaseEntity: models.BaseEntity{ID: "t"}}, "coder", acpToolCall{id: "call-" + toolCallSecret, tool: "read", status: "ok"})
	if len(store.calls) != 1 || strings.Contains(store.calls[0].CallID, toolCallSecret) {
		t.Fatalf("rows = %+v, want one with no secret in its call id", store.calls)
	}
}
