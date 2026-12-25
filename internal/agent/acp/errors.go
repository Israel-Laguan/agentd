package acp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentd/internal/models"
)

// ErrModelMismatch is returned when session/new reports a model other than
// the configured one: an unknown id is not refused, the agent silently picks
// another (opencode 2.2.5), which may be paid.
var ErrModelMismatch = errors.New("acp: the session runs another model")

// quotaError matches quota and rate errors the agent reports as text.
var quotaError = regexp.MustCompile(`(?i)\b429\b|rate[ _-]?limit|too many requests|quota|insufficient (?:balance|credits)|usage limit`)

// ErrProvider marks a quota or outage error of the provider behind an agent,
// apart from those of the providers agentd itself calls.
var ErrProvider = errors.New("acp agent")

// outageError matches how an agent says that its model provider is down.
var outageError = regexp.MustCompile(`(?i)\b(?:http|status(?: code)?)[ :=]*5\d\d\b|internal server error|bad gateway|service unavailable|gateway time-?out|overloaded` +
	`|connection (?:refused|reset by peer)|no such host|network is unreachable|(?:i/o|tls handshake) timeout|sent nothing for` +
	`|\b(?:ECONNREFUSED|ECONNRESET|ENOTFOUND|EAI_AGAIN|ETIMEDOUT)\b`)

// filePath matches paths and URLs, whose words say nothing about the error. It
// needs two characters after the slash, to leave "i/o timeout" whole.
var filePath = regexp.MustCompile(`/[^\s"'\\]{2,}`)

// retryAfter finds "retry after 1h0m0s", "Retry-After: 30" or "try again in 5 minutes".
var retryAfter = regexp.MustCompile(`(?i)(?:retry[ _-]?after|(?:retry|try again) in)["':= ]*((?:\d+(?:\.\d+)?\s*[a-z]*\s*)+)`)

var durationPart = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(ms|[a-z]?)[a-z]*`)

// RetryAfter is how long text, an agent's error, says to wait; 0 when it does
// not say. A number without a unit is seconds, as in the HTTP header.
func RetryAfter(text string) time.Duration {
	m := retryAfter.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	units := map[string]time.Duration{"": time.Second, "ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}
	total := 0.0
	for _, part := range durationPart.FindAllStringSubmatch(m[1], -1) {
		unit, ok := units[strings.ToLower(part[2])]
		if !ok {
			break // the sentence went on
		}
		n, _ := strconv.ParseFloat(part[1], 64)
		total += n * float64(unit)
	}
	return time.Duration(min(total, float64(1000*24*time.Hour)))
}

// fail names why op failed: the caller cancelled, the process died, the
// agent's provider refused for quota or rate, or is down (either way the task
// waits), or the agent's own error.
func (p *process) fail(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("acp: %s: %w", op, ctx.Err())
	}
	// The quota check names the agent's error before the dead-process branch:
	// a quota error from an agent that exits right after reporting it is still
	// a quota error, not a plain process exit.
	if p.quotaRefused(err.Error()) {
		return fmt.Errorf("%w: %w: %s: %v", models.ErrLLMQuotaExceeded, ErrProvider, op, err)
	}
	// Only a prompt reaches the provider. Before it, a refused connection is
	// agentd's own MCP server or the agent's setup, which no wait repairs.
	if op == "session/prompt" && outageError.MatchString(filePath.ReplaceAllString(err.Error(), "")) {
		return fmt.Errorf("%w: %w: %s: %v", models.ErrLLMUnreachable, ErrProvider, op, err)
	}
	if p.dead() {
		select {
		case <-p.exited:
			return fmt.Errorf("acp: agent process exited during %s: %v (%v)%s", op, p.waitErr, err, p.stderr.suffix())
		case <-time.After(time.Second):
			return fmt.Errorf("acp: agent process exited during %s: %w%s", op, err, p.stderr.suffix())
		}
	}
	return fmt.Errorf("acp: %s: %w", op, err)
}

func (p *process) quotaRefused(text string) bool {
	noPaths := filePath.ReplaceAllString(text, "")
	return quotaError.MatchString(noPaths) || slices.ContainsFunc(p.quotaErrors, func(own string) bool {
		in := noPaths
		if strings.Contains(own, "/") {
			in = text // the adapter names a URL or a path itself
		}
		return strings.Contains(strings.ToLower(in), strings.ToLower(own))
	})
}
