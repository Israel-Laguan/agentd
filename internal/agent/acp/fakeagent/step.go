package fakeagent

import (
	"encoding/json"
	"fmt"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// Step is one scripted action of a prompt turn. Set one field per step.
type Step struct {
	// Message streams one agent_message_chunk.
	Message string `json:"message,omitempty"`
	// Permission asks the client for permission and then streams
	// "permission: <optionId>" or "permission: cancelled".
	Permission *Permission `json:"permission,omitempty"`
	// WaitCancel blocks until the client cancels the prompt.
	WaitCancel bool `json:"wait_cancel,omitempty"`
	// Cancels streams "cancels: N", the prompts this process saw cancelled.
	Cancels bool `json:"cancels,omitempty"`
	// Stop ends the turn with this stop reason, the way opencode ends one
	// cancelled after a rejected permission.
	Stop acp.StopReason `json:"stop,omitempty"`
	// Error fails the prompt with this message.
	Error string `json:"error,omitempty"`
	// Touch and Stderr are side effects: they happen beside the step's one main
	// action (Message, Exit, Stop, ...), so a step can write a line and then exit.
	// Touch writes a file with this base name in the session's workspace, holding
	// Content: a readiness marker a journey can see from outside the jail, or the
	// change a coding task asks for.
	Touch   string `json:"touch,omitempty"`
	Content string `json:"content,omitempty"`
	// Stderr writes this line to the process's stderr, so a test can check
	// that the driver keeps a dying agent's last words.
	Stderr string `json:"stderr,omitempty"`
	// Exit, when not zero, ends the process with this code, mid-prompt.
	Exit int `json:"exit,omitempty"`
	// Tool calls a tool on the session's "agentd" http MCP server and
	// streams "tool: <text>" or "tool error: <text>".
	Tool *Tool `json:"tool,omitempty"`
	// Did reports a tool call of this kind that ran and completed.
	Did acp.ToolKind `json:"did,omitempty"`
	// Call reports a tool call with its input, status and output.
	Call *ToolCall `json:"call,omitempty"`
	// Usage reports this turn's token counts, as an agent's PromptResponse does.
	Usage *acp.Usage `json:"usage,omitempty"`
	// Unverified ends the turn normally, but says in _meta why the work is not
	// verified, as agenth does after a failed command.
	Unverified string `json:"unverified,omitempty"`
	// SleepMS waits this many milliseconds, or until the prompt is cancelled,
	// so a task stays RUNNING long enough for a journey to interrupt it.
	SleepMS int `json:"sleep_ms,omitempty"`
	// Echo completes the task through report_outcome with a summary of the
	// prompt lines that contain this text, so a journey can see what agentd put
	// in the prompt. Script lines are left out, or the script would match itself.
	Echo string `json:"echo,omitempty"`
	// Next is what the session's next prompt that is not a script runs, as
	// an agent answers agentd's own follow-up.
	Next []Step `json:"next,omitempty"`
}

// Tool is the MCP tool call a Tool step makes.
type Tool struct {
	Name string `json:"name"`
	Args any    `json:"args,omitempty"`
}

// ToolCall is the tool call a Call step reports. With no Status it is started
// and never finished, as when an agent is stopped in the middle of a call.
type ToolCall struct {
	Kind      acp.ToolKind       `json:"kind"`
	Title     string             `json:"title,omitempty"`
	RawInput  any                `json:"raw_input,omitempty"`
	RawOutput any                `json:"raw_output,omitempty"`
	Status    acp.ToolCallStatus `json:"status,omitempty"`
}

// toolCall is the call a Did or a Call step reports, or nil.
func (s Step) toolCall() *ToolCall {
	if s.Did != "" {
		return &ToolCall{Kind: s.Did, Title: "did " + string(s.Did), Status: acp.ToolCallStatusCompleted}
	}
	return s.Call
}

// Permission is the tool call a Permission step asks about.
type Permission struct {
	Kind     acp.ToolKind `json:"kind"`
	Title    string       `json:"title,omitempty"`
	RawInput any          `json:"raw_input,omitempty"`
	// CallID, when set, starts the call with this id and Kind before asking
	// permission for it. It lets a test drive the driver's merge of a recorded
	// kind: the agent names the call in its start and then asks with the title
	// only (ToolCallUpdate.Kind is optional).
	CallID string `json:"call_id,omitempty"`
}

// Script is the prompt that runs steps.
func Script(steps ...Step) string {
	b, err := json.Marshal(steps)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// echoStep reports a completed outcome whose summary carries the prompt's size
// and its lines containing match, so "absent" is distinguishable from "not read".
func echoStep(match, prompt string) Step {
	var lines []string
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if _, isScript := parseScriptLine(trimmed); strings.Contains(line, match) && !isScript {
			lines = append(lines, trimmed)
		}
	}
	summary := fmt.Sprintf("echo bytes=%d matched=%d: %s", len(prompt), len(lines), strings.Join(lines, " | "))
	return Step{Tool: &Tool{Name: "report_outcome", Args: map[string]any{
		"outcome": "completed", "summary": summary, "result": map[string]any{"summary": summary},
	}}}
}
