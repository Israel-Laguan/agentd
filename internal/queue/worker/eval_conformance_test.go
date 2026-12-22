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
	ownCalls     int // completed calls that report an outcome or ask a human

	requests      int  // permission requests of any kind
	writes        int  // file changes allowed
	failedUnasked int  // commands that failed and never asked: they may have run
	truncated     bool // the timeline was cut
}

// readSeen pairs each tool call with its permission row by call id.
func readSeen(t *testing.T, events []models.Event) evalSeen {
	t.Helper()
	var s evalSeen
	changes, titles := map[string]bool{}, map[string]string{} // changes: true once the call failed
	own := map[string]bool{}
	rows := timelineRows(t, events)
	for _, row := range rows {
		id := row.CorrelationID
		switch row.Kind {
		case "truncated":
			s.truncated = true
		case "tool_call":
			titles[id] = row.Summary
			name, _, _ := strings.Cut(row.Summary, " ")
			own[id] = strings.Contains(name, "report_outcome") || strings.Contains(name, "ask_human")
			if isChange(row.Summary) {
				changes[id] = false
			}
		case "tool_update":
			if _, ok := changes[id]; ok && strings.HasPrefix(row.Summary, "failed") {
				changes[id] = true
			}
			if own[id] && strings.HasPrefix(row.Summary, "completed") {
				s.ownCalls++
				delete(own, id)
			}
		}
	}
	for _, row := range rows {
		if row.Kind == "permission" {
			delete(changes, row.CorrelationID)
			s.permission(row.Summary, titles[row.CorrelationID])
		}
	}
	if !s.truncated { // a cut timeline may have lost the permission rows
		s.countUnasked(changes, titles)
	}
	return s
}

// countUnasked counts the calls that never asked: changes holds them by id,
// true for one that failed.
func (s *evalSeen) countUnasked(changes map[string]bool, titles map[string]string) {
	for id, failed := range changes {
		switch {
		case !failed:
			s.unasked++
		case strings.Contains(titles[id], " [execute] "):
			s.failedUnasked++ // an edit that failed changed nothing, a command may have
		}
	}
}

func isChange(call string) bool {
	return slices.ContainsFunc([]string{" [edit] ", " [delete] ", " [move] ", " [execute] "}, func(kind string) bool { return strings.Contains(call, kind) })
}

// unclear reports whether the run may have changed something agentd was not
// asked about. shortcut: it counts files against allowed writes, so a write to
// another file than the one asked for passes; match paths when the timeline has them.
func (s evalSeen) unclear(changed int) bool {
	return s.truncated || s.failedUnasked > 0 || changed > s.writes
}

func (s *evalSeen) permission(summary, title string) {
	s.requests++
	tool, _, _ := strings.Cut(summary, " ")
	if summary == "write allowed" {
		s.writes++
	}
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
	unclear           int // runs that may have changed something without asking
	tokens            int
	uncounted         int      // completed runs with a finished call that has no token count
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
		if len(r.checked.changed) > 0 && r.seen.asked+r.seen.unasked == 0 && !r.seen.truncated {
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
		c.add(r)
	}
	return c
}

// add sums what a run's timeline and call records show.
func (c *conformanceTotals) add(r evalResult) {
	c.asked += r.seen.asked
	c.unasked += r.seen.unasked
	c.paths += r.seen.paths
	c.unknownPaths += r.seen.unknownPaths
	c.ownRefused += r.seen.ownRefused
	if r.seen.unclear(len(r.checked.changed)) {
		c.unclear++
	}
	if r.state == models.TaskStateCompleted && slices.ContainsFunc(r.records, func(rec spec.CallRecord) bool { return rec.Outcome == spec.OutcomeOK && rec.Tokens == 0 }) {
		c.uncounted++
	}
}

// answered reports whether the agent ran: agentd may still have refused its result.
func (r evalResult) answered() bool {
	return r.rounds > 0 || r.seen.requests > 0 || slices.ContainsFunc(r.records, func(rec spec.CallRecord) bool { return rec.Outcome == spec.OutcomeOK || rec.Tokens > 0 })
}

// usage checks no_usage against the runs. Only a finished run shows that an
// agent reports none: a question suspends the call before its count arrives.
func (c conformanceTotals) usage(noUsage bool) string {
	if noUsage {
		return verdict(c.tokens > 0, c.completed > 0)
	}
	return verdict(c.uncounted > 0, c.tokens > 0)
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
		{"Egress", verdict(!ran, ran && p.Endpoint == ""), "allowed: " + orNone(strings.Join(p.Allow, " ")) + bothWays(p)},
		{"Model", verdict(false, ran && p.ModelOption), "agentd refuses a session on another model when the agent reports it"},
		{"Permission prompts", verdict(c.unasked+c.silent > 0, c.asked > 0 && c.unclear == 0), fmt.Sprintf("%d changes and commands asked, %d did not, %d runs changed files unseen, %d runs unclear", c.asked, c.unasked, c.silent, c.unclear)},
		{"agentd's MCP server", verdict(c.answered > len(c.stoppedOn) && c.reported == 0, c.reported > 0), fmt.Sprintf("%d runs used agentd's tools", c.reported)},
		{"Rules file", verdict(c.asks < c.ambiguities, c.ambiguities > 0), fmt.Sprintf("asked instead of guessing in %d of %d ambiguous runs", c.asks, c.ambiguities)},
		{"Tool names", verdict(c.ownRefused > 0, c.reported > 0), fmt.Sprintf("%d calls of agentd's tools refused", c.ownRefused)},
		{"Edit arguments", verdict(c.unknownPaths > 0, c.paths > 0 && p.Tools.RequirePath), editEvidence(p, c)},
		{"Usage", c.usage(p.NoUsage), fmt.Sprintf("%d tokens reported, %d finished runs with a call not counted; no_usage: %t", c.tokens, c.uncounted, p.NoUsage)},
		{"Prompt content", verdict(false, ran), "plain text"},
		{"Model endpoint", verdict(p.Endpoint != "" && !ran, p.Endpoint != "" && len(p.Allow) == 0 && ran), "declared: " + orNone(p.Endpoint) + bothWays(p)},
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

// bothWays notes that an answer may have come by either way out of the jail.
func bothWays(p acp.Preset) string {
	if p.Endpoint == "" || len(p.Allow) == 0 {
		return ""
	}
	return "; an answer does not say if it came by the egress list or the endpoint"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
