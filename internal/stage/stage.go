// Package stage is the seam between agentd and the agents it asks for work.
// Each stage makes one Agent.Call with its prompt, the JSON contract it must
// satisfy and the workspace access it may use. The core applies the result.
package stage

import (
	"context"
	"encoding/json"
	"errors"

	"agentd/internal/gateway/spec"
)

// Stage names where in agentd's pipeline a call belongs.
type Stage string

const (
	StageIntake       Stage = "intake"
	StageTaskCreation Stage = "task_creation"
	StageExecution    Stage = "execution"
)

// WorkspaceAccess is what a stage may do to the project workspace. The zero
// value is AccessNone, so a stage gets no access unless it asks for it.
type WorkspaceAccess int

const (
	AccessNone WorkspaceAccess = iota
	AccessReadOnly
	AccessWrite
)

// Outcome is how a stage ended.
//
// OutcomeNeedsHuman means the stage cannot finish without a person. The
// worker hands it to Worker.AskHuman (hitl_tasks.go), which records the
// question and blocks the task.
type Outcome string

const (
	OutcomeCompleted  Outcome = "completed"
	OutcomeNeedsHuman Outcome = "needs_human"
)

// StageRequest is one call to an Agent. Purpose is explicit, not read from
// ctx, so two stages that build the same prompt can still be told apart.
// The task ID still travels in ctx (spec.TaskIDFromContext).
type StageRequest struct {
	Stage    Stage
	Purpose  spec.Purpose
	Context  []spec.PromptMessage
	Contract Contract
	Access   WorkspaceAccess
	// Temperature is the sampling temperature for this call. Each stage keeps
	// the value its prompt was tuned with.
	Temperature float64
	// The fields below pin an agent, provider or model. Left empty, the
	// purpose's route picks them.
	AgentID   string
	Provider  string
	Model     string
	MaxTokens int
	// Attrs are the task facts routing rules match. Zero for a call with no task.
	Attrs spec.TaskAttrs
}

// Validate reports a request that is missing what every call needs.
func (r StageRequest) Validate() error {
	switch {
	case r.Stage == "":
		return errors.New("stage: stage is required")
	case r.Purpose == "":
		return errors.New("stage: purpose is required")
	case r.Contract.decode == nil:
		return errors.New("stage: contract is required")
	}
	return nil
}

// StageResult is what a stage returned. Output is the validated JSON, which
// the caller unmarshals into its own type. TokenUsage and UsageDetails count
// every attempt and are set when Call fails too, so a caller that records
// tokens records what a failed call cost. The agent itself records nothing.
type StageResult struct {
	Outcome Outcome
	Output  json.RawMessage
	// Progress is the agent's streamed text, when available, including on failure.
	Progress     string
	FailedTools  []string
	FilesTouched []string
	Plan         string
	TokenUsage   int
	UsageDetails spec.UsageDetails
}

// ErrNeedsHuman is returned by a caller that handed a NeedsHuman stage result to
// a person. The task is blocked on that question, so the caller stops its work
// on the task rather than continuing without the stage's answer.
var ErrNeedsHuman = errors.New("stage: needs a human decision")

// ErrSuspended is returned when a call stopped on a permission a human must
// decide (an approval gate's HITL subtask); a later call asks again once the
// human decided. The ACP driver returns it as acp.ErrSuspended.
var ErrSuspended = errors.New("acp: call suspended for human approval")

// ErrHumanHandoffFailed is returned when a NeedsHuman result could not be
// recorded for a person. It does not match ErrNeedsHuman, so callers treat
// the task as failed instead of blocked.
var ErrHumanHandoffFailed = errors.New("stage: human handoff failed")

// ErrUnverifiedCompletion is returned when an agent reported Completed on a
// task that must change the workspace, with no evidence of work behind it:
// UNVERIFIED_COMPLETION, the builtin's B-082 gate. The task goes to a human,
// never to COMPLETED.
var ErrUnverifiedCompletion = errors.New("stage: UNVERIFIED_COMPLETION: completed without a workspace change")

// ErrUnfinishedCompletion is returned when an agent reported Completed, but its
// run was stopped or it says itself that the work is not verified. The task goes
// to a human too.
var ErrUnfinishedCompletion = errors.New("stage: UNVERIFIED_COMPLETION: reported completed, but the run did not end well")

// Agent runs a stage. A ModelAgent is one gateway call; other kinds may use
// tools and the workspace.
type Agent interface {
	Call(ctx context.Context, req StageRequest) (StageResult, error)
}
