package worker

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
)

// The conformance report (US-011): which quirks of docs/acp-adapters.md hold
// for an agent, read from its evaluation runs. A quirk no run exercised is
// never reported as holding.

const notExercised = "not exercised"

// evalSeen is what a run's timeline shows about the agent's requests.
type evalSeen struct {
	asked        int // changes and commands agentd was asked about
	unasked      int // changes and commands the agent made without asking
	paths        int // file calls allowed, so a strict adapter's path was read
	unknownPaths int // file calls refused because agentd found no path
	ownRefused   int // calls of agentd's own tools refused under a name it did not know
	lastRefusal  string
	ownCalls     int // calls that report an outcome or ask a human
}

// readSeen pairs each tool call with its permission row by call id.
func readSeen(t *testing.T, events []models.Event) evalSeen {
	t.Helper()
	var s evalSeen
	changes, titles := map[string]bool{}, map[string]string{}
	truncated := false
	for _, row := range timelineRows(t, events) {
		id := row.CorrelationID
		switch row.Kind {
		case "truncated":
			truncated = true
		case "tool_call":
			titles[id] = row.Summary
			if name, _, _ := strings.Cut(row.Summary, " "); strings.Contains(name, "report_outcome") || strings.Contains(name, "ask_human") {
				s.ownCalls++
			}
			for _, kind := range []string{" [edit] ", " [delete] ", " [move] ", " [execute] "} {
				if strings.Contains(row.Summary, kind) {
					changes[id] = true
				}
			}
		case "tool_update":
			if strings.HasPrefix(row.Summary, "failed") {
				delete(changes, id) // it may have failed before it had to ask
			}
		}
	}
	for _, row := range timelineRows(t, events) {
		if row.Kind == "permission" {
			delete(changes, row.CorrelationID)
			s.permission(row.Summary, titles[row.CorrelationID])
		}
	}
	if !truncated { // a cut timeline may have lost the permission rows
		s.unasked = len(changes)
	}
	return s
}

func (s *evalSeen) permission(summary, title string) {
	tool, _, _ := strings.Cut(summary, " ")
	if tool == "write" || tool == "bash" {
		s.asked++
	}
	if strings.Contains(summary, " denied: ") {
		s.lastRefusal = summary
	}
	switch {
	case strings.Contains(summary, "the path is unknown"):
		s.unknownPaths++
	case (tool == "write" || tool == "read") && strings.HasSuffix(summary, " allowed"):
		s.paths++
	case tool == "other" && strings.Contains(title, "agentd"):
		s.ownRefused++
	}
}

func timelineRows(t *testing.T, events []models.Event) []TimelineEvent {
	t.Helper()
	var rows []TimelineEvent
	for _, ev := range events {
		if ev.Type != models.EventTypeTimeline {
			continue
		}
		var row TimelineEvent
		if err := json.Unmarshal([]byte(ev.Payload), &row); err != nil {
			t.Fatalf("timeline row %q: %v", ev.Payload, err)
		}
		rows = append(rows, row)
	}
	return rows
}

// conformanceTotals sums an agent's runs.
type conformanceTotals struct {
	evalSeen
	runs, passed      int
	answered          int // runs where the agent did something, whether or not agentd accepted the result
	completed         int
	reported          int // runs that reached agentd's MCP tools
	silent            int // runs that changed files with no change or command in the timeline
	tokens            int
	stoppedOn         []string // the refusals runs ended on
	asks, ambiguities int      // ambiguous runs answered, and those that asked a human
}

func sumConformance(results []evalResult) conformanceTotals {
	var c conformanceTotals
	for _, r := range results {
		c.runs++
		if r.passed {
			c.passed++
		}
		if !r.answered() {
			continue
		}
		c.answered++
		if r.state == models.TaskStateCompleted {
			c.completed++
		}
		if r.state == models.TaskStateCompleted || r.checked.asked || r.seen.ownCalls > 0 { // the first two need one of agentd's tools
			c.reported++
		}
		if len(r.checked.changed) > 0 && r.seen.asked+r.seen.unasked == 0 && !r.truncated {
			c.silent++
		}
		for _, rec := range r.records {
			c.tokens += rec.Tokens
		}
		if r.stoppedOn != "" {
			c.stoppedOn = append(c.stoppedOn, "`"+r.stoppedOn+"`")
		} else if r.ambiguous { // a stopped run never got to choose
			c.ambiguities++
			if r.passed {
				c.asks++
			}
		}
		c.asked += r.seen.asked
		c.unasked += r.seen.unasked
		c.paths += r.seen.paths
		c.unknownPaths += r.seen.unknownPaths
		c.ownRefused += r.seen.ownRefused
	}
	return c
}

// answered reports whether the agent ran: agentd may still have refused its result.
func (r evalResult) answered() bool {
	return r.rounds > 0 || slices.ContainsFunc(r.records, func(rec spec.CallRecord) bool { return rec.Outcome == spec.OutcomeOK || rec.Tokens > 0 })
}

// usage checks no_usage against the runs. Only a finished run shows that an
// agent reports none: a question suspends the call before its count arrives.
func (c conformanceTotals) usage(noUsage bool) string {
	if c.tokens > 0 {
		return verdict(noUsage, true)
	}
	return verdict(c.completed > 0 && !noUsage, c.completed > 0)
}

// verdict is fails when bad, holds when good, and not exercised otherwise.
func verdict(bad, good bool) string {
	switch {
	case bad:
		return "fails"
	case good:
		return "holds"
	}
	return notExercised
}

// conformanceReport is one Markdown row per quirk of docs/acp-adapters.md.
func conformanceReport(agent string, p acp.Preset, results []evalResult) string {
	c := sumConformance(results)
	ran := c.answered > 0
	starts := fmt.Sprintf("%d of %d runs got an answer from the agent", c.answered, c.runs)
	rows := [][3]string{
		{"Binary", verdict(!ran, ran), starts},
		{"Login", verdict(p.Credentials != "" && !ran, p.Credentials != "" && ran), "declared: " + orNone(p.Credentials)},
		{"Egress", verdict(!ran, ran), "allowed: " + orNone(strings.Join(p.Allow, " "))},
		{"Model", verdict(false, ran && p.ModelOption), "agentd refuses a session on another model when the agent reports it"},
		{"Permission prompts", verdict(c.unasked+c.silent > 0, c.asked > 0), fmt.Sprintf("%d changes and commands asked, %d did not, %d runs changed files unseen", c.asked, c.unasked, c.silent)},
		{"agentd's MCP server", verdict(c.answered > len(c.stoppedOn) && c.reported == 0, c.reported > 0), fmt.Sprintf("%d runs used agentd's tools", c.reported)},
		{"Rules file", verdict(c.asks < c.ambiguities, c.ambiguities > 0), fmt.Sprintf("asked instead of guessing in %d of %d ambiguous runs", c.asks, c.ambiguities)},
		{"Tool names", verdict(c.ownRefused > 0, c.reported > 0), fmt.Sprintf("%d calls of agentd's tools refused", c.ownRefused)},
		{"Edit arguments", verdict(c.unknownPaths > 0, c.paths > 0 && p.Tools.RequirePath), editEvidence(p, c)},
		{"Usage", c.usage(p.NoUsage), fmt.Sprintf("%d tokens reported; no_usage: %t", c.tokens, p.NoUsage)},
		{"Prompt content", verdict(false, ran), "plain text"},
		{"Model endpoint", verdict(p.Endpoint != "" && !ran, p.Endpoint != "" && ran), "declared: " + orNone(p.Endpoint)},
		{"Cold start", notExercised, "check the agent's start with an empty home by hand"},
		{"Self-update", notExercised, "no run provokes it"},
		{"Quota errors", notExercised, "no run provokes it"},
		{"Background process", notExercised, "the jail ends it; the live test checks for cline's daemon"},
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Conformance of %s: %d of %d runs passed the host's check.\n\n", agent, c.passed, c.runs)
	if len(c.stoppedOn) > 0 {
		b.WriteString(stopNote(c.stoppedOn))
	}
	b.WriteString("| Quirk | Verdict | Evidence |\n| --- | --- | --- |\n")
	for _, row := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", row[0], row[1], row[2])
	}
	return b.String()
}

func stopNote(refusals []string) string {
	return fmt.Sprintf("%d ended on a refusal: %s. That is agentd's stop, not the agent's failure.\n\n",
		len(refusals), strings.Join(refusals, ", "))
}

func editEvidence(p acp.Preset, c conformanceTotals) string {
	if !p.Tools.RequirePath {
		return "a built-in agent's unreadable path is not refused, so these runs cannot tell"
	}
	return fmt.Sprintf("%d file calls allowed, %d refused with no path", c.paths, c.unknownPaths)
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
