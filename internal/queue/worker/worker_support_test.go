package worker

import (
	agenthooks "agentd/internal/agent/hooks"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"agentd/internal/gateway"
	"agentd/internal/models"
)

func TestValidateProjectWorkspaceRejectsOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "..", "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &Worker{projectsDir: root}
	err := w.validateProjectWorkspace(models.Project{BaseEntity: models.BaseEntity{ID: "project-1"}, WorkspacePath: outside})
	if !errors.Is(err, models.ErrSandboxViolation) {
		t.Fatalf("validateProjectWorkspace error = %v, want sandbox violation", err)
	}
}

func TestValidateProjectWorkspaceRejectsSystemSentinel(t *testing.T) {
	w := &Worker{projectsDir: t.TempDir()}
	if err := w.validateProjectWorkspace(models.Project{BaseEntity: models.BaseEntity{ID: "_system"}, WorkspacePath: "_system"}); !errors.Is(err, models.ErrSandboxViolation) {
		t.Fatalf("validateProjectWorkspace error = %v, want sandbox violation", err)
	}
}

func TestShellQuoteWorkspacePath(t *testing.T) {
	if got, want := shellQuote("/tmp/project with space"), `'/tmp/project with space'`; got != want {
		t.Fatalf("shellQuote = %q, want %q", got, want)
	}
}

func TestTruncateToMaxMultibyteInput(t *testing.T) {
	input := strings.Repeat("界", maxOutputSummaryLength)
	if got := truncateToMax(input, maxOutputSummaryLength); got != input {
		t.Fatalf("truncateToMax changed input at max length: got %d runes, want %d", utf8.RuneCountInString(got), maxOutputSummaryLength)
	}

	overLimit := input + "界"
	got := truncateToMax(overLimit, maxOutputSummaryLength)
	if gotLen := utf8.RuneCountInString(got); gotLen != maxOutputSummaryLength {
		t.Fatalf("truncateToMax length = %d runes, want %d", gotLen, maxOutputSummaryLength)
	}
	if !strings.HasSuffix(got, truncationSuffix) {
		t.Fatalf("truncateToMax result should include truncation suffix")
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncateToMax result should be valid UTF-8")
	}
}

func TestEmitToolResultValidJSONWithoutSuccessIsSuccessfulOutput(t *testing.T) {
	sink := &mockEventSink{}
	w := &Worker{sink: sink}
	task := models.Task{
		BaseEntity: models.BaseEntity{ID: "task-test-123"},
		ProjectID:  "proj-test-456",
	}
	call := gateway.ToolCall{
		ID:       "call-json-output",
		Function: gateway.ToolCallFunction{Name: "read"},
	}
	result := `{"answer":42}`

	w.emitToolResult(context.Background(), task, call, agenthooks.SuccessResult(call.ID, result, 25))

	if len(sink.events) != 1 {
		t.Fatalf("events = %d, want 1", len(sink.events))
	}

	var event ToolResultEvent
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &event); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if event.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", event.ExitCode)
	}
	if event.OutputSummary != result {
		t.Fatalf("OutputSummary = %q, want %q", event.OutputSummary, result)
	}
	if event.StdoutBytes != len(result) {
		t.Fatalf("StdoutBytes = %d, want %d", event.StdoutBytes, len(result))
	}
	if event.StderrBytes != 0 {
		t.Fatalf("StderrBytes = %d, want 0", event.StderrBytes)
	}
}

func TestEmitToolResultExplicitJSONFailures(t *testing.T) {
	tests := []struct {
		name     string
		tr       agenthooks.ToolResult
		wantExit int
	}{
		{
			name: "error",
			tr: agenthooks.ToolResult{
				CallID:   "call-json-failure",
				Status:   agenthooks.ToolStatusError,
				Content:  agenthooks.ToolErrorPrefix + `{"error":"boom"}`,
				ExitCode: -1,
			},
			wantExit: -1,
		},
		{
			name: "fatal",
			tr: agenthooks.ToolResult{
				CallID:   "call-json-failure",
				Status:   agenthooks.ToolStatusFatal,
				Content:  `{"FatalError":"boom"}`,
				ExitCode: -1,
			},
			wantExit: -1,
		},
		{
			name: "success false",
			tr: agenthooks.ToolResult{
				CallID:      "call-json-failure",
				Status:      agenthooks.ToolStatusError,
				Content:     `{"success":false,"exit_code":1}`,
				ExitCode:    1,
				ExitCodeSet: true,
			},
			wantExit: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &mockEventSink{}
			w := &Worker{sink: sink}
			task := models.Task{
				BaseEntity: models.BaseEntity{ID: "task-test-123"},
				ProjectID:  "proj-test-456",
			}
			call := gateway.ToolCall{
				ID:       "call-json-failure",
				Function: gateway.ToolCallFunction{Name: "bash"},
			}

			w.emitToolResult(context.Background(), task, call, tc.tr)

			if len(sink.events) != 1 {
				t.Fatalf("events = %d, want 1", len(sink.events))
			}

			var event ToolResultEvent
			if err := json.Unmarshal([]byte(sink.events[0].Payload), &event); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if event.ExitCode != tc.wantExit {
				t.Fatalf("ExitCode = %d, want %d", event.ExitCode, tc.wantExit)
			}
		})
	}
}

func TestEmitToolResultJSONEnvelopeByteCounts(t *testing.T) {
	sink := &mockEventSink{}
	w := &Worker{sink: sink}
	task := models.Task{
		BaseEntity: models.BaseEntity{ID: "task-test-123"},
		ProjectID:  "proj-test-456",
	}
	call := gateway.ToolCall{
		ID:       "call-json-envelope",
		Function: gateway.ToolCallFunction{Name: "bash"},
	}
	result := `{"Success":true,"ExitCode":0,"Stdout":"hello","Stderr":"warn"}`

	w.emitToolResult(context.Background(), task, call, agenthooks.SuccessResult(call.ID, result, 25))

	if len(sink.events) != 1 {
		t.Fatalf("events = %d, want 1", len(sink.events))
	}

	var event ToolResultEvent
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &event); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if event.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", event.ExitCode)
	}
	if event.StdoutBytes != len("hello") {
		t.Fatalf("StdoutBytes = %d, want %d", event.StdoutBytes, len("hello"))
	}
	if event.StderrBytes != len("warn") {
		t.Fatalf("StderrBytes = %d, want %d", event.StderrBytes, len("warn"))
	}
}

func TestNilNeedsContextInterceptorReturnsFalse(t *testing.T) {
	w := NewWorker(nil, nil, nil, nil, nil, WorkerOptions{})
	ctx := context.Background()
	task := models.Task{BaseEntity: models.BaseEntity{ID: "test-task"}}
	content := "some decision output"
	if got := w.runNeedsContextInterceptor(ctx, task, content); got {
		t.Fatal("runNeedsContextInterceptor with nil field returned true, want false")
	}
}
