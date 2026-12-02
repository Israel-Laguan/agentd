package worker

// Harness test helpers (T-082). These live in a host test file so non-host
// tests can build harness values without importing harness packages.

import (
	"context"
	"time"

	agentcontext "agentd/internal/agent/context"
	hooks "agentd/internal/agent/hooks"
	agentsubagent "agentd/internal/agent/subagent"
	agenttools "agentd/internal/agent/tools"
	"agentd/internal/capabilities"
	"agentd/internal/gateway"
	"agentd/internal/sandbox"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestToolExecutor builds an agenttools.ToolExecutor for tests.
func newTestToolExecutor(sb sandbox.Executor, dir string, env []string, timeout time.Duration) *agenttools.ToolExecutor {
	return agenttools.NewToolExecutor(sb, dir, env, timeout)
}

// newTestCapabilityRegistry builds an empty capabilities.Registry for tests.
func newTestCapabilityRegistry() *capabilities.Registry {
	return capabilities.NewRegistry()
}

// newInjectionTestWorker builds a worker with a fake capability for injection tests.
func newInjectionTestWorker(t interface {
	Helper()
	TempDir() string
}) (*Worker, *agenttools.ToolExecutor, *mockEventSink, map[string]string) {
	t.Helper()
	sink := &mockEventSink{}
	mockSB := &mockExecSandbox{result: sandbox.Result{Stdout: "external api response\n", Success: true}}
	registry := capabilities.NewRegistry()
	registry.Register("fake", fakeCapabilityCallAdapter{
		name:  "fake",
		tools: []gateway.ToolDefinition{{Name: "capability_tool", Description: "x", Parameters: &gateway.FunctionParameters{Type: "object"}}},
	})
	w := NewHostWorker(&mockAgenticStore{}, nil, mockSB, nil, sink, WorkerOptions{Capabilities: registry, MaxToolIterations: 5})
	executor := agenttools.NewToolExecutor(mockSB, t.TempDir(), sandbox.BuildSandboxEnv(nil, nil), 0)
	return w, executor, sink, map[string]string{"capability_tool": "fake"}
}

// fakeSuccessExecutor is a sandbox that always succeeds.
type fakeSuccessExecutor struct{}

func (fakeSuccessExecutor) Execute(ctx context.Context, payload sandbox.Payload) (sandbox.Result, error) {
	return sandbox.Result{Success: true}, nil
}

// Harness result-builder helpers for non-host tests (T-082).

func agentJSONErrorf(format string, args ...any) string {
	return agenttools.JSONErrorf(format, args...)
}

func agentSandboxFailureJSON(result sandbox.Result) string {
	return agenttools.SandboxFailureJSON(result)
}

func agentClassifyBuiltinToolResult(callID, toolName, raw string, elapsedMs int64) hooks.ToolResult {
	return agenttools.ClassifyBuiltinToolResult(callID, toolName, raw, elapsedMs)
}

func agentClassifyPrecomputedToolResult(callID, toolName, raw string, elapsedMs int64) hooks.ToolResult {
	return agenttools.ClassifyPrecomputedToolResult(callID, toolName, raw, elapsedMs)
}

func TestSubagentDelegate_NestedDelegation(t *testing.T) {
	workspace := t.TempDir()
	subagentDir := filepath.Join(workspace, ".agentd", "subagents")
	if err := os.MkdirAll(subagentDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Nested definition
	nestedContent := `# Subagent: nested

## Purpose

do the actual work
`
	if err := os.WriteFile(filepath.Join(subagentDir, "nested.md"), []byte(nestedContent), 0644); err != nil {
		t.Fatalf("write nested def: %v", err)
	}

	gw := &subagentMockGateway{
		responses: []gateway.AIResponse{
			{
				ToolCalls: []gateway.ToolCall{
					{ID: "1", Type: "function", Function: gateway.ToolCallFunction{
						Name:      "delegate",
						Arguments: `{"subagent":"nested","task":"do nested work"}`,
					}},
				},
			},
			{Content: "nested done"},
			{Content: "parent complete"},
		},
	}

	parentDef := agentsubagent.SubagentDefinition{
		Name:         "parent",
		Purpose:      "delegate to nested",
		AllowedTools: []string{"delegate"},
	}

	delegate := agentsubagent.NewSubagentDelegate(gw, nil, workspace, nil, 0, 0).WithMaxDelegationDepth(2)
	result, err := delegate.Delegate(context.Background(), parentDef, "parent task", "", "", 0.2, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != agentsubagent.SubagentStatusSuccess {
		t.Fatalf("expected success, got %s: %s", result.Status, result.Error)
	}
	if !strings.Contains(result.Output, "parent complete") {
		t.Errorf("expected output to contain 'parent complete', got: %s", result.Output)
	}

	requests := gw.requestSnapshot()
	if len(requests) != 3 {
		t.Fatalf("expected 3 gateway calls (parent, nested, parent-final), got %d", len(requests))
	}
}

func TestSubagentDelegate_ExecuteToolDepthExceeded(t *testing.T) {
	t.Parallel()

	delegate := agentsubagent.NewSubagentDelegate(nil, nil, t.TempDir(), nil, 0, 0)
	toolExec := newTestToolExecutor(nil, t.TempDir(), nil, 0)

	def := agentsubagent.SubagentDefinition{
		Name:         "test",
		Purpose:      "test",
		AllowedTools: []string{"delegate"},
	}

	call := gateway.ToolCall{
		ID:   "1",
		Type: "function",
		Function: gateway.ToolCallFunction{
			Name:      "delegate",
			Arguments: `{"subagent":"nested","task":"do something"}`,
		},
	}

	result := delegate.ExecuteTool(context.Background(), call, def, toolExec)
	if !strings.Contains(result, "depth exceeded") {
		t.Errorf("expected depth exceeded error, got: %s", result)
	}
}

// ---------------------------------------------------------------------------

const agentDefaultStallThreshold = agentcontext.DefaultStallThreshold

func agentNewGoalTracker(taskID, projectID string) *agentcontext.GoalTracker {
	return agentcontext.NewGoalTracker(taskID, projectID)
}
