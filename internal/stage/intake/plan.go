package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/stage"
)

// hostFactPlanningRule keeps plans about the machine itself executable: tasks run
// as shell commands in a jailed workspace, so facts must come from commands.
const hostFactPlanningRule = "\nTasks run as shell commands inside the project workspace and cannot read files outside it, so never name /etc, /proc or /sys paths in task descriptions. " +
	"When the request asks about this machine's OS or hardware, gather the facts with commands such as uname -a, hostnamectl, lscpu, free -h, lsblk and df -h, " +
	"saving each output to a file, and finish with a task titled \"" + models.HostReportTaskTitle + "\" that builds report.md from those files; never state facts you did not collect. " +
	"Name files with bare relative file names such as cpu_info.txt (never a /workspace or workspace/ prefix), and give every collecting task a ref_id and the report task a depends_on listing all of them, because tasks without depends_on run in parallel."

// workspaceChangePlanningRule asks for the flag the worker's evidence gate reads
// (PR 11): a flagged task finishes only with a changed file (B-123).
const workspaceChangePlanningRule = "\nSet requires_workspace_change to true on every task that must create, change or delete a file in the project workspace. " +
	"Set it to false on a task that only reasons or writes text, such as a summary or a review. " +
	"Leave it out on a task that only runs commands, such as tests or a build: it needs write access but may change no file. " +
	"When unsure whether a task changes the workspace, leave it out: an omitted value keeps write access, while an explicit false is read-only. " +
	"A request that only asks for an answer in text, whether it is a question, an explanation, a comparison, pros and cons, a recommendation or an opinion, " +
	"and does not ask to change the project, is one task with requires_workspace_change false: it creates no file, runs no command, " +
	"and has no separate task that writes the answer to disk."

// vagueRequestPlanningRule makes the plan step ask instead of planning discovery
// for a request that names no target or outcome (B-085). A request that asks
// for a concrete read-only answer, such as facts about this machine, is not vague.
const vagueRequestPlanningRule = "\nIf the request names no target and no outcome, such as \"make my app better\" or \"improve it\", do not plan tasks that only explore the project to find out what to do. " +
	"Set clarification_question to one specific question that asks what should change and how the user will know it is done, and leave tasks empty. " +
	"A request for a concrete answer, such as facts about this machine, is not vague: plan it."

func phasePlanningPrompt(maxTasksPerPhase int) string {
	base := "Create an agentd DraftPlan. Output ONLY valid JSON.\n" + models.DraftPlan{}.SchemaHint() + hostFactPlanningRule + workspaceChangePlanningRule + vagueRequestPlanningRule
	if maxTasksPerPhase <= 0 {
		return base
	}
	return base + fmt.Sprintf(
		"\nEmit at most %d tasks. If more work remains, make the last task titled %q with a description summarizing remaining work.",
		maxTasksPerPhase,
		"Plan Phase 2",
	)
}

// Plan asks agent for a DraftPlan for userIntent, tagged with purpose, and
// trims it to maxTasksPerPhase. Callers that create tasks from a purpose other
// than a chat intake pass that purpose explicitly.
//
// The plan may carry a ClarificationQuestion and no tasks (B-085); every caller
// must check it.
func Plan(ctx context.Context, agent stage.Agent, purpose spec.Purpose, maxTasksPerPhase int, userIntent string, instructions ...string) (*models.DraftPlan, error) {
	return PlanInStage(ctx, agent, stage.StageIntake, purpose, maxTasksPerPhase, userIntent, instructions...)
}

// PlanInStage is Plan for a caller whose call belongs to another stage: the
// next-phase plan is task creation, but it uses the same prompt and contract.
func PlanInStage(ctx context.Context, agent stage.Agent, st stage.Stage, purpose spec.Purpose, maxTasksPerPhase int, userIntent string, instructions ...string) (*models.DraftPlan, error) {
	plan, result, err := PlanInStageWithResult(ctx, agent, st, purpose, maxTasksPerPhase, userIntent, instructions...)
	if err != nil {
		return nil, err
	}
	if plan == nil || result.Output == nil {
		return nil, nil
	}
	return plan, nil
}

// PlanInStageWithResult returns the stage result so callers can account for its
// usage even when decoding or provider validation fails. instructions are
// appended to the system prompt, so routing directives stay out of the user
// text the plan echoes into its description.
func PlanInStageWithResult(ctx context.Context, agent stage.Agent, st stage.Stage, purpose spec.Purpose, maxTasksPerPhase int, userIntent string, instructions ...string) (*models.DraftPlan, stage.StageResult, error) {
	res, err := agent.Call(ctx, stage.StageRequest{
		Stage:   st,
		Purpose: purpose,
		Context: []spec.PromptMessage{
			{Role: "system", Content: strings.Join(append([]string{phasePlanningPrompt(maxTasksPerPhase)}, instructions...), "\n")},
			{Role: "user", Content: userIntent},
		},
		Contract:    stage.NewContract[models.DraftPlan](),
		Temperature: 0.2,
	})
	if err != nil {
		return nil, res, err
	}
	plan, err := decode[models.DraftPlan](res)
	if err != nil {
		return nil, res, err
	}
	trimmed := enforcePhaseCap(*plan, maxTasksPerPhase)
	return &trimmed, res, nil
}

// decode reads the validated output of a stage into T. A reply that asks for a
// person is not an answer: it is reported as stage.ErrNeedsHuman, never decoded
// into an empty T. Intake has no task to block, so its callers report the error
// as they report any other intake failure.
func decode[T any](res stage.StageResult) (*T, error) {
	if res.Outcome == stage.OutcomeNeedsHuman {
		return nil, fmt.Errorf("%w: intake reply asked for a person", stage.ErrNeedsHuman)
	}
	var v T
	if err := json.Unmarshal(res.Output, &v); err != nil {
		return nil, fmt.Errorf("%w: %v", models.ErrInvalidJSONResponse, err)
	}
	return &v, nil
}
