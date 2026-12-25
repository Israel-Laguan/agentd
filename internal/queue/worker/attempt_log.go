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
	// attemptStopped is an attempt that ended without settling its task: a
	// person or a daemon stop cancelled it, its next run took over, the task
	// could not be read, or its result could not be stored.
	attemptStopped = "stopped"

	maxAttemptError = 500
	// maxStderrLine caps one logged line of an agent's stderr.
	maxStderrLine = 4096
	// maxStderrBuffer is the longest line that is scrubbed whole. A longer one is
	// left out: a secret cut at the end of the buffer would not be recognized.
	maxStderrBuffer = 64 << 10
	// maxKeyMarker is more than a private key's BEGIN or END marker takes.
	maxKeyMarker = 128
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

// unsettledResult tells an attempt that was stopped from one whose task was
// blocked without the worker recording it.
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

var pemKeyMarker = regexp.MustCompile(`-----(BEGIN|END) ([A-Z ]*PRIVATE KEY)-----`)

// stderrLog logs an agent's stderr line by line at debug level while it runs.
type stderrLog struct {
	log     *slog.Logger
	scrub   sandbox.Scrubber
	line    []byte
	tooLong bool
	// inKey is the type of a private key from its BEGIN to the END of that type,
	// or to the end of the output for a key that was cut. The scrubber sees one
	// line at a time.
	inKey string
}

func (l *stderrLog) Write(b []byte) (int, error) {
	for rest := b; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		for len(part) > 0 {
			if len(l.line) == maxStderrBuffer {
				l.tooLong = true
				l.trackKey()
				// The tail stays, for a marker that is only partly in the buffer.
				l.line = append(l.line[:0], l.line[maxStderrBuffer-maxKeyMarker:]...)
			}
			n := min(len(part), maxStderrBuffer-len(l.line))
			l.line, part = append(l.line, part[:n]...), part[n:]
		}
		if ended {
			l.flush()
		}
		rest = after
	}
	return len(b), nil
}

func (l *stderrLog) flush() {
	wasInKey := l.inKey != ""
	l.trackKey()
	line := bytes.TrimSpace(l.line)
	switch {
	case l.tooLong:
		l.log.Debug("agent stderr", "line", fmt.Sprintf("(line over %d bytes left out)", maxStderrBuffer))
	case len(line) > 0 && !wasInKey:
		l.log.Debug("agent stderr", "line", scrubAndCap(l.scrub, string(line), maxStderrLine))
	}
	l.line, l.tooLong = l.line[:0], false
}

// trackKey notes whether the text so far ends inside a private key.
func (l *stderrLog) trackKey() {
	for _, marker := range pemKeyMarker.FindAllSubmatch(l.line, -1) {
		begins, keyType := string(marker[1]) == "BEGIN", string(marker[2])
		if begins && l.inKey == "" {
			l.inKey = keyType
		} else if !begins && l.inKey == keyType {
			l.inKey = ""
		}
	}
}
