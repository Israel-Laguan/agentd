package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/sandbox"
	"agentd/internal/testutil"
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

// cancelOnceStarted cancels when the agent is in its turn, which it shows by
// touching the file "started".
func cancelOnceStarted(ctx context.Context, t *testing.T, cancel context.CancelFunc, project models.Project) {
	t.Helper()
	if err := os.MkdirAll(project.WorkspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(project.WorkspacePath, "started")); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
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
		"stopped":   {steps: []fakeagent.Step{{Touch: "started", SleepMS: 60_000}}, maxRetries: 3, cancel: true, want: attemptStopped, wantErr: "canceled"},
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
				cancelOnceStarted(ctx, t, cancel, project)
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

// A key comes one line at a time, and a long secret may cross the logged length.
func TestStderrLogHidesSecretsThatCrossLinesOrTheCap(t *testing.T) {
	t.Parallel()
	const body = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC"
	long := "SECRET<" + strings.Repeat("s", 2000) + ">"
	for name, tc := range map[string]struct {
		in, hidden string
		want       []string
	}{
		"key":                   {"before.\n-----BEGIN PRIVATE KEY-----\n" + body + "\n\n" + body + "\n-----END PRIVATE KEY-----\nafter.\n", body, []string{"before.", "[REDACTED]", "after."}},
		"key on a line":         {"-----BEGIN PRIVATE KEY-----\\n" + body + "\\n-----END PRIVATE KEY-----\nafter.\n", body, []string{"[REDACTED]", "after."}},
		"key never ends":        {"-----BEGIN PRIVATE KEY-----\n" + strings.Repeat(body+"\n", 300), body, []string{"[REDACTED]"}},
		"key after the buffer":  {strings.Repeat("x", maxStderrBuffer-10) + "-----BEGIN PRIVATE KEY-----\n" + body + "\n-----END PRIVATE KEY-----\nafter.\n", body, []string{"(line over 65536 bytes left out)", "after."}},
		"key after two buffers": {strings.Repeat("x", 2*maxStderrBuffer) + "-----BEGIN PRIVATE KEY-----" + strings.Repeat("x", 100) + "\n" + body + "\n", body, []string{"(line over 65536 bytes left out)"}},
		"another key's end":     {"-----BEGIN PRIVATE KEY-----\n-----END RSA PRIVATE KEY-----\n" + body + "\n-----END PRIVATE KEY-----\nafter.\n", body, []string{"[REDACTED]", "after."}},
		"another key inside":    {"-----BEGIN PRIVATE KEY-----\n-----BEGIN RSA PRIVATE KEY-----\n-----END RSA PRIVATE KEY-----\n" + body + "\n", body, []string{"[REDACTED]"}},
		"a certificate's end":   {"-----BEGIN PRIVATE KEY-----\n-----END CERTIFICATE-----\n" + body + "\n", body, []string{"[REDACTED]"}},
		"secret over the cap":   {strings.Repeat("x", maxStderrLine-200) + long + "\n", "SECRET<s", nil},
		"line too long":         {strings.Repeat("x", maxStderrBuffer-10) + long + "\nafter.\n", "SECRET<s", []string{"(line over 65536 bytes left out)", "after."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lines := &logLines{}
			l := &stderrLog{log: slog.New(slog.NewJSONHandler(lines, &slog.HandlerOptions{Level: slog.LevelDebug})), scrub: sandbox.NewScrubber([]string{"SECRET<s+>"})}
			if _, err := l.Write([]byte(tc.in)); err != nil {
				t.Fatal(err)
			}
			l.flush()
			got := lines.with("agent stderr")
			for i, line := range got {
				if text := line["line"].(string); strings.Contains(text, tc.hidden) || (tc.want != nil && (i >= len(tc.want) || text != tc.want[i])) {
					t.Fatalf("line %d = %.200q, want %q", i, text, tc.want)
				}
			}
			if tc.want != nil && len(got) != len(tc.want) {
				t.Fatalf("%d lines, want %q", len(got), tc.want)
			}
		})
	}
}

// B-138: a stopped attempt that ends late says so, whatever the next run did.
func TestAStoppedAttemptDoesNotLogTheNextRunsResult(t *testing.T) {
	ctx := context.WithValue(context.Background(), attemptLogKey{}, &attemptLog{})
	store, sink := testutil.NewFakeStore(), &mockEventSink{}
	old := runningTask(t, store)
	nextRun(t, store, old)
	w := NewWorker(testutil.NewContendedStateStore(store, 1), nil, nil, nil, sink, WorkerOptions{})
	w.requeue(ctx, old, "golden checks failed")
	if got := attemptOf(ctx).result; got != "" {
		t.Fatalf("result = %q after a requeue that moved nothing", got)
	}
	for _, event := range sink.events {
		if event.Type == "RETRY" || event.Type == models.EventTypeTimeline {
			t.Fatalf("%s was recorded for a task that was not requeued", event.Type)
		}
	}
	next := mustGetTask(t, store, old.ID)
	if _, _, err := store.BlockTaskWithSubtasks(ctx, next.ID, next.UpdatedAt, []models.DraftTask{{Title: "ask"}}); err != nil {
		t.Fatal(err)
	}
	if got := w.unsettledResult(ctx, old); got != attemptStopped {
		t.Fatalf("result = %q, want %q", got, attemptStopped)
	}
}

// An approved draft is committed without an agent run; its line still says who did it.
func TestAnApprovedReviewLogsItsAgent(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewFakeStore()
	setupReviewProfile(t, store, ctx, "")
	w := NewWorker(store, nil, &routingTestSandbox{}, nil, nil, WorkerOptions{})
	task := materializeLegacyReviewTask(t, store, ctx, "review-log", "task-review-log")
	w.createReviewHandoff(ctx, task, "approved draft")
	completeReviewSubtask(t, store, ctx, task.ID)
	lines := captureLog(t, slog.LevelInfo)
	w.Process(ctx, requeueParentTask(t, store, ctx, task.ID))
	if line := lines.one(t, "task attempt ended"); line["agent"] != string(executionAgentReview) || line["result"] != attemptCompleted {
		t.Fatalf("line = %v", line)
	}
}

// A person may answer, and the task be READY again, before the line is written.
func TestAHandoffIsLoggedAsBlockedWhateverHappensNext(t *testing.T) {
	for name, handOff := range map[string]func(context.Context, *Worker, models.Task){
		"review":    func(ctx context.Context, w *Worker, task models.Task) { w.createReviewHandoff(ctx, task, "draft") },
		"ask human": func(ctx context.Context, w *Worker, task models.Task) { _ = w.AskHuman(ctx, task, "Which?", nil) },
		"prompt":    func(ctx context.Context, w *Worker, task models.Task) { w.createPromptHandoff(ctx, task, "y/n") },
		"breakdown": func(ctx context.Context, w *Worker, task models.Task) {
			w.applyBreakdown(ctx, task, []planning.SplitSubtask{{Title: "part one", Description: "d"}, {Title: "part two", Description: "d"}}, "too big")
		},
		"healing": func(ctx context.Context, w *Worker, task models.Task) {
			w.createHealingHandoff(ctx, task, planning.HealingAction{Type: planning.HealingActionHuman, StepName: planning.HealingStepHumanHandoff}, "failed")
		},
		"tool approval": func(ctx context.Context, w *Worker, task models.Task) {
			_, _ = NewBlockingApprovalHandler(w.store).RequestApproval(ctx, ApprovalRequest{TaskID: task.ID, TaskUpdatedAt: task.UpdatedAt, ToolName: "bash"})
		},
		"provider": func(ctx context.Context, w *Worker, task models.Task) {
			w.createProviderExhaustedHandoff(ctx, task, models.ErrLLMQuotaExceeded)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), attemptLogKey{}, &attemptLog{})
			store := testutil.NewFakeStore()
			task := runningTask(t, store)
			w := NewWorker(store, nil, nil, nil, &mockEventSink{}, legacyCapOptions())
			handOff(ctx, w, task)
			blocked := mustGetTask(t, store, task.ID)
			if blocked.State != models.TaskStateBlocked {
				t.Fatalf("task = %s, want BLOCKED", blocked.State)
			}
			if _, err := store.UpdateTaskState(ctx, task.ID, blocked.UpdatedAt, models.TaskStateReady); err != nil {
				t.Fatal(err)
			}
			lines := captureLog(t, slog.LevelInfo)
			w.logAttempt(ctx, task, time.Now())
			if line := lines.one(t, "task attempt ended"); line["result"] != attemptBlocked {
				t.Fatalf("line = %v, want result %q", line, attemptBlocked)
			}
		})
	}
}
