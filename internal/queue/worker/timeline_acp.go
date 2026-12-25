package worker

import (
	"cmp"
	"context"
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
		r.newInput(c.ToolCallId, c.RawInput)
		r.Add("tool_call", string(c.ToolCallId), fmt.Sprintf("%s [%s] %s %s", c.Title, c.Kind, c.Status, marshal(c.RawInput)))
	case u.ToolCallUpdate != nil:
		c := u.ToolCallUpdate
		status := ""
		if c.Status != nil {
			status = string(*c.Status)
		}
		if input := r.newInput(c.ToolCallId, c.RawInput); input != "" {
			for _, loc := range c.Locations { // first: a long content would push the path past the cut
				status += " " + loc.Path
			}
			status += " " + input
		}
		r.Add("tool_update", string(c.ToolCallId), fmt.Sprintf("%s %s", status, toolOutput(c)))
	case u.Plan != nil:
		r.Add("plan", "", marshal(u.Plan.Entries))
	}
}

// newInput is a call's input when it differs from the one last written, else
// "": opencode starts a call with none and sends it in a later update (B-121).
func (r *timelineRecorder) newInput(id acpsdk.ToolCallId, raw any) string {
	input := marshal(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	if input == "" || input == "{}" || input == r.inputs[id] {
		return ""
	}
	if r.inputs == nil {
		r.inputs = map[acpsdk.ToolCallId]string{}
	}
	r.inputs[id] = input
	return input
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
		r.emit(models.EventTypeACPPermissionDenied, r.clip(summary))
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
