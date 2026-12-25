package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"agentd/internal/agent/acp/fakeagent"
)

const logSecret = "sk-abcdefghijklmnopqrstuvwxyz"

// logLines collects the default logger's records, as a JSON handler writes them.
type logLines struct {
	mu    sync.Mutex
	lines []map[string]any
}

func (l *logLines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var line map[string]any
	if err := json.Unmarshal(b, &line); err != nil {
		return 0, err
	}
	l.lines = append(l.lines, line)
	return len(b), nil
}

func (l *logLines) with(msg string) []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got []map[string]any
	for _, line := range l.lines {
		if line["msg"] == msg {
			got = append(got, line)
		}
	}
	return got
}

func (l *logLines) one(t *testing.T, msg string) map[string]any {
	t.Helper()
	got := l.with(msg)
	if len(got) != 1 {
		t.Fatalf("%d lines, want 1: %v", len(got), got)
	}
	return got[0]
}

func captureLog(t *testing.T, level slog.Level) *logLines {
	t.Helper()
	lines, prev := &logLines{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(lines, &slog.HandlerOptions{Level: level})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return lines
}

// T-090: the daemon log alone says how each attempt ended, and why. Not
// parallel: it replaces the default logger.
func TestEachAttemptLogsHowItEnded(t *testing.T) {
	summary := map[string]any{"summary": "did it"}
	boom := fakeagent.Step{Error: "status 500 with " + logSecret}
	for name, tc := range map[string]struct {
		steps      []fakeagent.Step
		maxRetries int
		cancel     bool
		start      func([]string, string, string) (ACPRun, error)
		want       string
		wantErr    string
	}{
		"completed": {steps: []fakeagent.Step{report(summary), {Usage: &acpsdk.Usage{InputTokens: 30, OutputTokens: 12, TotalTokens: 42}}}, maxRetries: 3, want: attemptCompleted},
		"retried":   {steps: []fakeagent.Step{{Stop: acpsdk.StopReasonCancelled}}, maxRetries: 3, want: attemptRetried, wantErr: "cancelled its turn"},
		"failed":    {steps: []fakeagent.Step{{Stderr: "status 500 with " + logSecret}, {Exit: 3}}, maxRetries: 1, want: attemptFailed, wantErr: "status 500 with [REDACTED]"},
		"blocked":   {steps: []fakeagent.Step{{Tool: &fakeagent.Tool{Name: "ask_human", Args: map[string]any{"question": "Which format?"}}}}, maxRetries: 3, want: attemptBlocked},
		"stopped":   {steps: []fakeagent.Step{{SleepMS: 60_000}}, maxRetries: 3, cancel: true, want: attemptStopped, wantErr: "canceled"},
		"no jail":   {start: noJailStart, maxRetries: 3, want: attemptFailed, wantErr: "bwrap is not installed"},
		"provider":  {steps: []fakeagent.Step{boom}, maxRetries: 3, want: attemptRetried, wantErr: "status 500 with [REDACTED]"},
	} {
		t.Run(name, func(t *testing.T) {
			w, store, task, project, profile, _, _ := acpFixture(t, fakeagent.Script(tc.steps...), false)
			w.store, w.maxRetries = ctxWriteStore{store}, tc.maxRetries
			if tc.start != nil {
				w.acp.Start = tc.start
			}
			lines := captureLog(t, slog.LevelInfo)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			w.dispatchProcess(ctx, task, project, profile)

			line := lines.one(t, "task attempt ended")
			errText, _ := line["error"].(string)
			if line["task_id"] != task.ID || line["agent"] != "coder" || line["attempt"] != 0.0 || line["duration"] == nil ||
				line["result"] != tc.want || !strings.Contains(errText, tc.wantErr) || (tc.wantErr == "") != (errText == "") {
				t.Fatalf("line = %v, want result %s with error %q", line, tc.want, tc.wantErr)
			}
			if strings.Contains(errText, logSecret) {
				t.Fatalf("the secret is in the log: %s", errText)
			}
			if tokens, ok := line["tokens"]; ok != (name == "completed") || (ok && tokens != 42.0) {
				t.Fatalf("tokens = %v, want 42 on the attempt that reports usage, none on the others", line["tokens"])
			}
		})
	}
}

func TestAgentStderrIsLoggedAtDebugOnly(t *testing.T) {
	for level, want := range map[slog.Level]int{slog.LevelDebug: 1, slog.LevelInfo: 0} {
		w, _, task, project, profile, _, _ := acpFixture(t, fakeagent.Script(fakeagent.Step{Stderr: "waiting 60s, key " + logSecret}, report(map[string]any{"summary": "x"})), false)
		lines := captureLog(t, level)
		w.dispatchProcess(context.Background(), task, project, profile)
		got := lines.with("agent stderr")
		if len(got) != want {
			t.Fatalf("level %s: %d stderr lines, want %d: %v", level, len(got), want, got)
		}
		if want == 1 && (got[0]["line"] != "waiting 60s, key [REDACTED]" || got[0]["task_id"] != task.ID || got[0]["agent"] != "coder") {
			t.Fatalf("stderr line = %v", got[0])
		}
	}
}

// A line may come in pieces, be endless, or lack its newline when the agent exits.
func TestStderrLogSplitsLines(t *testing.T) {
	lines := &logLines{}
	l := &stderrLog{log: slog.New(slog.NewJSONHandler(lines, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, part := range []string{"one\ntw", "o\n\n", strings.Repeat("x", 3*maxStderrLine), "\nlast"} {
		if n, err := l.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	l.flush()
	got := lines.with("agent stderr")
	if len(got) != 4 || got[0]["line"] != "one" || got[1]["line"] != "two" || len(got[2]["line"].(string)) > maxStderrLine+len(truncationSuffix) || got[3]["line"] != "last" {
		t.Fatalf("lines = %v", got)
	}
}
