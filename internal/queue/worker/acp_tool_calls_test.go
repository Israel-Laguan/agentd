package worker

import (
	"context"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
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

// runToolCalls runs a task whose fake agent makes calls, and returns the stored rows.
func runToolCalls(t *testing.T, end []fakeagent.Step, calls ...fakeagent.ToolCall) (*toolCallStore, models.Task) {
	t.Helper()
	var steps []fakeagent.Step
	for i := range calls {
		steps = append(steps, fakeagent.Step{Call: &calls[i]})
	}
	fake, task, project, profile := acpTask(t, fakeagent.Script(append(steps, end...)...), "do the thing", false)
	rt, _, _ := acpRuntime(t)
	store := &toolCallStore{FakeKanbanStore: fake}
	w := NewWorker(store, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{Routes: acpRoutes(), ACP: rt})
	w.dispatchProcess(context.Background(), task, project, profile)
	return store, task
}

func reported() []fakeagent.Step {
	return []fakeagent.Step{report(map[string]any{"summary": "done"})}
}

// B-119: the builtin loop's post hooks wrote these rows, and left with it.
func TestACPToolCallsAreRecordedOncePerCall(t *testing.T) {
	t.Parallel()
	done, failed := acpsdk.ToolCallStatusCompleted, acpsdk.ToolCallStatusFailed
	store, task := runToolCalls(t, reported(),
		fakeagent.ToolCall{Kind: acpsdk.ToolKindRead, Title: "Read a.go", RawInput: map[string]any{"filePath": "a.go"}, RawOutput: "abc", Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindSearch, Title: "grep", RawInput: map[string]any{"path": "."}, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindExecute, Title: "go test", RawInput: map[string]any{"command": "go test"}, RawOutput: map[string]any{"exitCode": 1}, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindEdit, Title: "Edit b.go", RawInput: map[string]any{"filePath": "b.go"}, Status: failed},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindOther, Title: `agentd__get_context: {"a":1}`, Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindFetch, Title: "Fetch a page", Status: done},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindExecute, Title: "sleep", RawInput: map[string]any{"command": "sleep 9"}},
	)
	want := []struct {
		tool, path, status string
		bytes              int
	}{
		{"read", "a.go", "ok", 3},
		{"search", "", "ok", 0},
		{"bash", "", "failed", len(`{"exitCode":1}`)},
		{"write", "b.go", "failed", 0},
		{"agentd__get_context", "", "ok", 0},
		{"fetch", "", "ok", 0},
		{"bash", "", "failed", 0}, // never finished
	}
	if len(store.calls) != len(want) {
		t.Fatalf("tool_calls = %+v, want %d rows", store.calls, len(want))
	}
	for i, w := range want {
		got := store.calls[i]
		if got.Tool != w.tool || got.Path != w.path || got.Status != w.status || got.ResultBytes != w.bytes || got.TaskID != task.ID || got.CallID == "" || got.At.IsZero() {
			t.Errorf("row %d = %+v, want %+v for task %s", i, got, w, task.ID)
		}
	}
}

// An agent that fails before it reports still leaves its calls.
func TestACPToolCallsAreRecordedWhenTheRunFails(t *testing.T) {
	t.Parallel()
	store, _ := runToolCalls(t, []fakeagent.Step{{Error: "boom"}},
		fakeagent.ToolCall{Kind: acpsdk.ToolKindRead, Title: "Read a.go", RawInput: map[string]any{"filePath": "a.go"}, Status: acpsdk.ToolCallStatusCompleted})
	if len(store.calls) != 1 {
		t.Fatalf("rows = %+v, want one", store.calls)
	}
}

func TestRecordedToolCallsHoldNoSecret(t *testing.T) {
	t.Parallel()
	store, _ := runToolCalls(t, reported(), fakeagent.ToolCall{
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
}
