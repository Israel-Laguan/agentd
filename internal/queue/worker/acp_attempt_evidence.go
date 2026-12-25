package worker

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	agentacp "agentd/internal/agent/acp"

	acp "github.com/coder/acp-go-sdk"
)

type acpAttemptCall struct {
	kind          acp.ToolKind
	status        acp.ToolCallStatus
	title         string
	input, output any
	content       []acp.ToolCallContent
	locations     []acp.ToolCallLocation
	started       time.Time
	reported      bool
}

type acpAttemptEvidence struct {
	tools agentacp.ToolNames // how the agent names a file in a call's input
	// onCall, when set, gets each call once: when it ends, or from result.
	onCall func(acpToolCall)
	mu     sync.Mutex
	calls  map[acp.ToolCallId]*acpAttemptCall
	order  []acp.ToolCallId
	plan   string
}

type acpAttemptFacts struct {
	Failures, Files []string
	Plan            string
}

// record keeps what an update says, and reports the call it ends.
func (e *acpAttemptEvidence) record(u acp.SessionUpdate) {
	if id := e.note(u); id != "" {
		e.report(id, false)
	}
}

// note returns the id of the call u is about, or "".
func (e *acpAttemptEvidence) note(u acp.SessionUpdate) acp.ToolCallId {
	e.mu.Lock()
	defer e.mu.Unlock()
	if u.Plan != nil {
		b, _ := json.Marshal(u.Plan.Entries)
		e.plan = string(b)
	}
	var id acp.ToolCallId
	var kind *acp.ToolKind
	var status *acp.ToolCallStatus
	var title *string
	var input, output any
	var content []acp.ToolCallContent
	var locations []acp.ToolCallLocation
	if c := u.ToolCall; c != nil {
		id, kind, status, title = c.ToolCallId, &c.Kind, &c.Status, &c.Title
		input, output, content, locations = c.RawInput, c.RawOutput, c.Content, c.Locations
	} else if c := u.ToolCallUpdate; c != nil {
		id, kind, status, title = c.ToolCallId, c.Kind, c.Status, c.Title
		input, output, content, locations = c.RawInput, c.RawOutput, c.Content, c.Locations
	} else {
		return ""
	}
	if e.calls == nil {
		e.calls = make(map[acp.ToolCallId]*acpAttemptCall)
	}
	c := e.calls[id]
	if c == nil {
		c = &acpAttemptCall{started: time.Now()}
		e.calls[id] = c
		e.order = append(e.order, id)
	}
	if kind != nil && *kind != "" {
		c.kind = *kind
	}
	if status != nil && *status != "" {
		c.status = *status
	}
	if title != nil {
		c.title = *title
	}
	if input != nil {
		c.input = input
	}
	if output != nil {
		c.output = output
	}
	if content != nil {
		c.content = content
	}
	if locations != nil {
		c.locations = locations
	}
	return id
}

// result is called once the run is over, and reports the calls that never ended.
func (e *acpAttemptEvidence) result() acpAttemptFacts {
	e.finish()
	e.mu.Lock()
	defer e.mu.Unlock()
	facts := acpAttemptFacts{Plan: e.plan}
	seen := map[string]bool{}
	for _, id := range e.order {
		c := e.calls[id]
		if c.failed() {
			input, _ := json.Marshal(c.input)
			output, _ := json.Marshal(c.output)
			content, _ := json.Marshal(c.content)
			title := c.title
			if c.status != acp.ToolCallStatusCompleted && c.status != acp.ToolCallStatusFailed {
				title += " (did not finish)"
			}
			facts.Failures = append(facts.Failures, fmt.Sprintf("%s; input: %s; output: %s; content: %s", title, input, output, content))
		}
		facts.Files = e.appendTouchedFiles(facts.Files, seen, c)
	}
	return facts
}

func (e *acpAttemptEvidence) appendTouchedFiles(files []string, seen map[string]bool, c *acpAttemptCall) []string {
	// An edit still in progress when the attempt stopped may have written.
	if (c.status != acp.ToolCallStatusCompleted && c.status != acp.ToolCallStatusInProgress) || (c.kind != acp.ToolKindEdit && c.kind != acp.ToolKindDelete && c.kind != acp.ToolKindMove) {
		return files
	}
	for _, path := range e.paths(c) {
		if path != "" && !seen[path] {
			seen[path] = true
			files = append(files, path)
		}
	}
	return files
}

// failed reports a call that did not complete, or a command that says it
// failed. Ask only once the call has ended or the run is over.
func (c *acpAttemptCall) failed() bool {
	if c.status != acp.ToolCallStatusCompleted {
		return true
	}
	return c.kind == acp.ToolKindExecute && nonzeroExit(c.output)
}

// paths are the files a file call names.
func (e *acpAttemptEvidence) paths(c *acpAttemptCall) []string {
	var paths []string
	for _, loc := range c.locations {
		paths = append(paths, loc.Path)
	}
	for _, content := range c.content {
		if content.Diff != nil {
			paths = append(paths, content.Diff.Path)
		}
	}
	if len(paths) == 0 {
		paths = e.tools.Paths(c.input)
	}
	return paths
}

// ACP does not require an exit code; only treat an explicitly reported,
// nonzero code as a failed completed command. cline lists one result per
// command, with success; opencode puts the code in metadata.exit (B-140).
func nonzeroExit(output any) bool {
	if results, ok := output.([]any); ok {
		return slices.ContainsFunc(results, func(result any) bool {
			fields, _ := result.(map[string]any)
			return fields["success"] == false
		})
	}
	fields, ok := output.(map[string]any)
	if !ok {
		return false
	}
	if meta, ok := fields["metadata"].(map[string]any); ok && nonzeroExit(meta) {
		return true
	}
	for _, key := range []string{"exitCode", "exit_code", "exit"} {
		switch n := fields[key].(type) {
		case float64:
			return n != 0
		case int:
			return n != 0
		case json.Number:
			v, err := n.Int64()
			return err == nil && v != 0
		}
	}
	return false
}
