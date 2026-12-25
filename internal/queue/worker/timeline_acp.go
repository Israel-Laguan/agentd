package worker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"agentd/internal/agent/acp"
	"agentd/internal/models"

	acpsdk "github.com/coder/acp-go-sdk"
)

// OnUpdate maps one ACP session/update to timeline rows.
func (r *timelineRecorder) OnUpdate(u acpsdk.SessionUpdate) {
	switch {
	case u.AgentThoughtChunk != nil && u.AgentThoughtChunk.Content.Text != nil:
		r.chunk("thought", u.AgentThoughtChunk.Content.Text.Text)
	case u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil:
		r.chunk("message", u.AgentMessageChunk.Content.Text.Text)
	case u.ToolCall != nil:
		c := u.ToolCall
		input := marshal(c.RawInput)
		if r.Add("tool_call", string(c.ToolCallId), fmt.Sprintf("%s [%s] %s%s %s", c.Title, c.Kind, c.Status, pathsOf(c.Locations), input)) {
			r.wroteInput(c.ToolCallId, input)
		}
	case u.ToolCallUpdate != nil:
		c := u.ToolCallUpdate
		status := ""
		if c.Status != nil {
			status = string(*c.Status)
		}
		input := r.newInput(c.ToolCallId, c.RawInput)
		if input != "" {
			status += pathsOf(c.Locations) + " " + input
		}
		if r.Add("tool_update", string(c.ToolCallId), fmt.Sprintf("%s %s", status, toolOutput(c))) && input != "" {
			r.wroteInput(c.ToolCallId, input)
		}
	case u.Plan != nil:
		r.Add("plan", "", marshal(u.Plan.Entries))
	}
}

// pathsOf goes before a call's input: a long content would push the path past the cut.
func pathsOf(locations []acpsdk.ToolCallLocation) string {
	paths := ""
	for _, loc := range locations {
		paths += " " + loc.Path
	}
	return paths
}

// newInput is a call's input when it differs from the one last written, else
// "": opencode starts a call with none and sends it in a later update (B-121).
func (r *timelineRecorder) newInput(id acpsdk.ToolCallId, raw any) string {
	input := marshal(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	if input == "" || input == "{}" || sha256.Sum256([]byte(input)) == r.inputs[id] {
		return ""
	}
	return input
}

// wroteInput is called once the row is recorded, so an input whose row was
// skipped is written with the call's next update.
func (r *timelineRecorder) wroteInput(id acpsdk.ToolCallId, input string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inputs == nil {
		r.inputs = map[acpsdk.ToolCallId][sha256.Size]byte{}
	}
	r.inputs[id] = sha256.Sum256([]byte(input))
}

// toolOutput is what a tool call returned. ACP makes rawOutput optional, and an
// agent may send the output as content alone, as agenth does.
func toolOutput(c *acpsdk.SessionToolCallUpdate) string {
	if c.RawOutput != nil {
		return marshal(c.RawOutput)
	}
	var out []string
	for _, part := range c.Content {
		if part.Content != nil && part.Content.Content.Text != nil {
			out = append(out, part.Content.Content.Text.Text)
		} else {
			out = append(out, marshal(part))
		}
	}
	return strings.Join(out, "\n")
}

// Permit records each verdict the next permitter gives. The driver's own
// refusals never reach next; they come through Verdict as the request's
// OnRefusal (T-087), so each verdict is recorded once.
func (r *timelineRecorder) Permit(next acp.Permitter) acp.Permitter {
	return func(ctx context.Context, p acp.Permission) (acp.Verdict, error) {
		v, err := next(ctx, p)
		if err != nil {
			return v, err
		}
		r.Verdict(p, v)
		return v, nil
	}
}

// Verdict writes one permission row; a refusal also writes an
// ACP_PERMISSION_DENIED event, the audit record.
func (r *timelineRecorder) Verdict(p acp.Permission, v acp.Verdict) {
	tool := cmp.Or(p.Tool, p.Kind)
	summary := fmt.Sprintf("%s allowed", tool)
	if !v.Allow {
		summary = fmt.Sprintf("%s denied: %s", tool, v.Reason)
		if v.Suspend {
			summary = fmt.Sprintf("%s suspended: %s", tool, v.Reason)
		}
		r.emit(models.EventTypeACPPermissionDenied, scrubAndCap(r.scrub, summary, maxTimelineSummary))
	}
	r.Add("permission", p.ToolCallID, summary)
}

func marshal(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}
