package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/gateway/spec"
	agentmcp "agentd/internal/mcp"
	"agentd/internal/models"
	"agentd/internal/sandbox"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

// outcomePrompt ends every prompt. Naming the tool is what made cline call it
// (SP-022); opencode calls it either way.
const outcomePrompt = "When you are done, call the report_outcome tool from the agentd MCP server. " +
	"If a detail the task needs is missing and the workspace cannot answer it, call its ask_human tool instead of guessing."

// maxLastWords is how many bytes of an agent's text a failure quotes.
const maxLastWords = 300

// repairPrompt is the one follow-up a session that ended with no outcome gets.
const repairPrompt = "You ended your turn without reporting an outcome. Call report_outcome from the agentd MCP server now " +
	"with the result of the task, or ask_human if a detail is missing. Change nothing else."

// ACPAgent runs a stage on an external agent over ACP (T-042): one session on
// Driver, with its own MCP server for the task, through which the agent
// reports. The report is checked, not trusted: a Completed on a task that must
// change the workspace needs evidence of work, as the builtin's B-082 gate does.
type ACPAgent struct {
	Driver *acp.Driver
	// Tools is how the agent names a call's input fields.
	Tools acp.ToolNames
	Store models.KanbanStore
	// ProjectID is the task's project, the only one the board reads see.
	ProjectID string
	// Sessions serves each session's MCP server, and MCPURL is where the
	// agent reaches it: "http://" + sandbox.JailMCPAddr from the jail.
	Sessions *agentmcp.SessionMux
	MCPURL   string
	// Permit answers the agent's permission requests (ACPPermitter).
	Permit acp.Permitter
	// Workspace is the directory the run works in, and Since is when the task's
	// first attempt started: a flagged task must have changed a file there.
	Workspace string
	Since     time.Time
	// Timeline, when set, records the session's updates (T-061).
	Timeline *timelineRecorder
	// OnToolCall, when set, gets each tool call the agent made, once.
	OnToolCall func(acpToolCall)
	// Scrub, when set, redacts the agent's text before a failure quotes it.
	Scrub sandbox.Scrubber
}

var _ stage.Agent = ACPAgent{}

// Call sends the context pack as the prompt and returns what the agent
// reported. A session that ends with no outcome gets one repair prompt, then
// fails with ErrNoOutcome. Only AccessWrite lets the agent write; AccessNone
// refuses every workspace permission.
func (a ACPAgent) Call(ctx context.Context, req stage.StageRequest) (stage.StageResult, error) {
	if err := req.Validate(); err != nil {
		return stage.StageResult{}, err
	}
	messages, err := fitStageContext(req.Context, acpContextBudget-len("\n\n")-len(outcomePrompt))
	if err != nil {
		return stage.StageResult{}, err
	}
	pack := renderContext(messages)
	session := agentmcp.NewSession(a.Store, agentmcp.SessionConfig{ProjectID: a.ProjectID, Contract: req.Contract, Context: pack})
	path, remove := a.Sessions.Add(session.HTTPHandler())
	defer remove()
	repaired := false
	evidence := acpAttemptEvidence{tools: a.Tools, onCall: a.OnToolCall}
	onUpdate := evidence.record
	var onRefusal func(acp.Permission, acp.Verdict)
	if a.Timeline != nil {
		defer a.Timeline.Flush()
		onUpdate = func(u acpsdk.SessionUpdate) { evidence.record(u); a.Timeline.OnUpdate(u) }
		onRefusal = a.Timeline.Verdict
	}
	watch := a.watch(req)
	run, err := a.Driver.Call(ctx, acp.Request{
		Prompt:      pack + "\n\n" + outcomePrompt,
		MCPServers:  []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Type: "http", Url: a.MCPURL + path, Headers: []acpsdk.HttpHeader{}}}},
		Permit:      a.Permit,
		OnRefusal:   onRefusal,
		OnUpdate:    onUpdate,
		ReadOnly:    req.Access != stage.AccessWrite,
		NoWorkspace: req.Access == stage.AccessNone,
		Followup: func() string {
			if _, err := session.Result(); repaired || !errors.Is(err, agentmcp.ErrNoOutcome) {
				return ""
			}
			repaired = true
			return repairPrompt
		},
	})
	evidence.finish()
	tokens := 0
	facts := evidence.result()
	if run.Usage != nil {
		tokens = run.Usage.TotalTokens
	}
	if err != nil {
		return stage.StageResult{TokenUsage: tokens, Progress: run.Text, FailedTools: facts.Failures, FilesTouched: facts.Files, Plan: facts.Plan}, err
	}
	res, err := session.Result()
	err = a.withStopReason(err, run)
	res.TokenUsage = tokens
	res.Progress = run.Text
	res.FailedTools, res.FilesTouched, res.Plan = facts.Failures, facts.Files, facts.Plan
	if err != nil {
		return res, err
	}
	if res.Outcome == stage.OutcomeCompleted {
		if err := checkCompleted(req.Stage, run, watch); err != nil {
			res.Outcome = ""
			return res, err
		}
	}
	return res, nil
}

// withStopReason adds why the agent stopped to an error for a missing outcome.
func (a ACPAgent) withStopReason(err error, run acp.Result) error {
	if !errors.Is(err, agentmcp.ErrNoOutcome) || run.StopReason == acpsdk.StopReasonEndTurn {
		return err
	}
	text := run.Text
	if a.Scrub != nil { // before the cut, which could split a secret
		text = a.Scrub.Scrub(text)
	}
	return fmt.Errorf("%w: it stopped with %q: %s", err, run.StopReason, lastWords(text))
}

// lastWords is the end of an agent's text, where it says why it stopped.
func lastWords(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > maxLastWords {
		text = "..." + strings.ToValidUTF8(text[len(text)-maxLastWords:], "")
	}
	return text
}

// checkCompleted is why a run's completed report does not count, or nil: the
// agent was stopped, by a limit or a refusal, it says its work is not verified,
// or nothing changed in a workspace that is watched. Only execution leaves work
// to verify: a plan or a question is all in the report.
func checkCompleted(st stage.Stage, run acp.Result, watch *workspaceWatch) error {
	executing := st == stage.StageExecution
	switch {
	case executing && run.StopReason != acpsdk.StopReasonEndTurn:
		return fmt.Errorf("%w: the agent stopped with %q", stage.ErrUnfinishedCompletion, run.StopReason)
	case executing && run.Unverified != "":
		return fmt.Errorf("%w: %s", stage.ErrUnfinishedCompletion, run.Unverified)
	case watch != nil && run.Evidence == 0 && !watch.changed():
		return stage.ErrUnverifiedCompletion
	}
	return nil
}

// watch watches the workspace of a run that must change it, or is nil. As the
// builtin's gate, only a run that could write is held to it.
func (a ACPAgent) watch(req stage.StageRequest) *workspaceWatch {
	flagged := req.Attrs.RequiresWorkspaceChange
	if flagged == nil || !*flagged || req.Access != stage.AccessWrite {
		return nil
	}
	return watchWorkspace(a.Workspace, a.Since)
}

// renderContext is the context pack as plain text: cline takes no other prompt.
func renderContext(messages []spec.PromptMessage) string {
	parts := make([]string, 0, len(messages))
	for _, m := range messages {
		if m.Content != "" {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}
