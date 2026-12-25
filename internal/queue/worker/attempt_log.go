package worker

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"agentd/internal/models"
	"agentd/internal/sandbox"
)

const (
	attemptCompleted = "completed"
	attemptRetried   = "retried"
	attemptFailed    = "failed"
	attemptBlocked   = "blocked"
	// attemptStopped is an attempt that ended with no result: a person or a
	// daemon stop cancelled it, or its result could not be stored.
	attemptStopped = "stopped"

	maxAttemptError = 500
	// maxStderrLine caps one logged line of an agent's stderr.
	maxStderrLine = 4096
)

type attemptLogKey struct{}

// attemptLog collects what one dispatch's log line says (T-090). The code that
// settles the task fills it, because a task made READY may run again at once,
// and its stored state is then the next attempt's.
type attemptLog struct {
	agent, result, err string
	tokens             int
}

// attemptOf is ctx's attempt, or a throwaway one outside a dispatch.
func attemptOf(ctx context.Context) *attemptLog {
	if a, ok := ctx.Value(attemptLogKey{}).(*attemptLog); ok {
		return a
	}
	return &attemptLog{}
}

// logAttempt writes the line for ctx's attempt. "attempt" is the retry count
// the attempt started with, as in the task's timeline.
func (w *Worker) logAttempt(ctx context.Context, task models.Task, started time.Time) {
	a := attemptOf(ctx)
	if a.result == "" {
		a.result = w.unsettledResult(ctx, task)
	}
	attrs := []any{"task_id", task.ID, "agent", a.agent, "attempt", task.RetryCount, "result", a.result,
		"duration", time.Since(started).Round(time.Millisecond)}
	if a.tokens > 0 { // cline reports none, and 0 would read as free
		attrs = append(attrs, "tokens", a.tokens)
	}
	level := slog.LevelInfo
	if a.err != "" && a.result != attemptCompleted {
		attrs = append(attrs, "error", scrubAndCap(w.sandboxScrubber, a.err, maxAttemptError))
		level = slog.LevelWarn
	}
	slog.Log(ctx, level, "task attempt ended", attrs...)
}

// unsettledResult tells a task that waits for a person or for subtasks from an
// attempt that was stopped: neither passes through a result or a requeue.
func (w *Worker) unsettledResult(ctx context.Context, task models.Task) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if fresh, err := w.store.GetTask(ctx, task.ID); err == nil && fresh != nil && fresh.State == models.TaskStateBlocked {
		return attemptBlocked
	}
	return attemptStopped
}

// scrubAndCap redacts, then caps, so a secret cut by the cap cannot survive it.
func scrubAndCap(scrub sandbox.Scrubber, s string, limit int) string {
	if scrub != nil {
		s = scrub.Scrub(s)
	}
	return truncateToMax(s, limit)
}

// stderrLog logs an agent's stderr line by line at debug level while it runs.
type stderrLog struct {
	log   *slog.Logger
	scrub sandbox.Scrubber
	line  []byte
}

// Write keeps the head of an overlong line, with the slack scrubbing needs.
func (l *stderrLog) Write(b []byte) (int, error) {
	for rest := b; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		l.line = append(l.line, part[:min(len(part), maxStderrLine+scrubSlack-len(l.line))]...)
		if ended {
			l.flush()
		}
		rest = after
	}
	return len(b), nil
}

func (l *stderrLog) flush() {
	if line := bytes.TrimSpace(l.line); len(line) > 0 {
		l.log.Debug("agent stderr", "line", scrubAndCap(l.scrub, string(line), maxStderrLine))
	}
	l.line = l.line[:0]
}
