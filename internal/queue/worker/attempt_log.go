package worker

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"regexp"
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
	// daemon stop cancelled it, its next run took over, or its result could not
	// be stored.
	attemptStopped = "stopped"

	maxAttemptError = 500
	// maxStderrLine caps one logged line of an agent's stderr.
	maxStderrLine = 4096
	// maxStderrBuffer is the longest line that is scrubbed whole. A longer one is
	// left out: a secret cut at the end of the buffer would not be recognized.
	maxStderrBuffer = 64 << 10
	// maxKeyLines is more than the longest private key has. It ends the search
	// for the END line of a key that was cut.
	maxKeyLines = 256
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
	fresh, err := w.store.GetTask(ctx, task.ID)
	if err == nil && fresh != nil && fresh.RunID == task.RunID && fresh.State == models.TaskStateBlocked {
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

var pemKeyBegin = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)

// stderrLog logs an agent's stderr line by line at debug level while it runs.
type stderrLog struct {
	log     *slog.Logger
	scrub   sandbox.Scrubber
	line    []byte
	tooLong bool
	// keyLines is how many more lines may belong to a private key that began on
	// an earlier line. The scrubber sees one line, so it cannot know them.
	keyLines int
}

func (l *stderrLog) Write(b []byte) (int, error) {
	for rest := b; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		room := maxStderrBuffer - len(l.line)
		l.tooLong = l.tooLong || len(part) > room
		l.line = append(l.line, part[:min(len(part), room)]...)
		if ended {
			l.flush()
		}
		rest = after
	}
	return len(b), nil
}

func (l *stderrLog) flush() {
	line := bytes.TrimSpace(l.line)
	if inKey := l.trackKey(line); len(line) > 0 && !inKey {
		text := fmt.Sprintf("(line over %d bytes left out)", maxStderrBuffer)
		if !l.tooLong {
			text = scrubAndCap(l.scrub, string(line), maxStderrLine)
		}
		l.log.Debug("agent stderr", "line", text)
	}
	l.line, l.tooLong = l.line[:0], false
}

// trackKey reports whether line is inside a private key that began earlier.
func (l *stderrLog) trackKey(line []byte) bool {
	inKey := l.keyLines > 0
	if inKey {
		l.keyLines--
	}
	if inKey && bytes.Contains(line, []byte("-----END")) {
		l.keyLines = 0
	}
	if begins := pemKeyBegin.FindAllIndex(line, -1); len(begins) > 0 && !bytes.Contains(line[begins[len(begins)-1][1]:], []byte("-----END")) {
		l.keyLines = maxKeyLines
	}
	return inKey
}
