package worker

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	agenthooks "agentd/internal/agent/hooks"
	"agentd/internal/gateway"
	"agentd/internal/gateway/truncation"
	"agentd/internal/models"
	"agentd/internal/sandbox"
)

const goldenEventType = "GOLDEN_CHECK_FAILURE"

type goldenCycle struct {
	Cycle    int    `json:"cycle"`
	Best     int    `json:"best"`
	Stall    int    `json:"stall"`
	Feedback string `json:"feedback"`
	Backend  string `json:"backend,omitempty"` // the sandbox that ran the checks, if one ran
}

type goldenCheckedKey struct{}

// goldenSettleKey carries a func the caller needs run before a failed check
// moves the task out of RUNNING: once it is READY another worker may claim it.
type goldenSettleKey struct{}

func settleBeforeGoldenExit(ctx context.Context) {
	if settle, ok := ctx.Value(goldenSettleKey{}).(func()); ok {
		settle()
	}
}

// checkGoldenCriteria executes every check and records failed cycles before
// requeueing, so both the limits and feedback survive a daemon restart.
func (w *Worker) checkGoldenCriteria(ctx context.Context, task models.Task) bool {
	if len(task.GoldenCriteria) == 0 || ctx.Value(goldenCheckedKey{}) == task.ID {
		return true
	}
	if err := models.ValidateGoldenCriteria(task.SuccessCriteria, task.GoldenCriteria); err != nil {
		settleBeforeGoldenExit(ctx)
		w.failTerminal(ctx, task, fmt.Errorf("invalid golden checks: %w", err), models.TaskStateFailedRequiresHuman)
		return false
	}
	project, err := w.store.GetProject(ctx, task.ProjectID)
	if err != nil || project == nil || strings.TrimSpace(project.WorkspacePath) == "" || w.sandbox == nil {
		settleBeforeGoldenExit(ctx)
		w.failTerminal(ctx, task, fmt.Errorf("golden checks unavailable: project workspace or sandbox unavailable: %v", err), models.TaskStateFailedRequiresHuman)
		return false
	}
	events, err := w.store.ListEventsByTask(ctx, task.ID)
	if err != nil {
		settleBeforeGoldenExit(ctx)
		w.requeue(ctx, task, fmt.Sprintf("read golden check history: %v", err))
		return false
	}
	previous := lastGoldenCycle(events)
	passed, failures, backend, err := w.runGoldenChecks(ctx, task, *project)
	if err != nil {
		settleBeforeGoldenExit(ctx)
		w.HandleGatewayError(ctx, task, fmt.Errorf("golden checks: %w", err))
		return false
	}
	w.timelineFor(ctx, task, "").Add("golden", "", goldenSummary(passed, len(failures), backend))
	if len(failures) == 0 {
		return true
	}
	cycle := nextGoldenCycle(previous, passed, failures)
	cycle.Backend = backend
	payload, _ := json.Marshal(cycle)
	liveCtx, cancel := liveContext(ctx)
	defer cancel()
	if err := w.store.AppendEvent(liveCtx, models.Event{ProjectID: task.ProjectID, TaskID: sql.NullString{String: task.ID, Valid: true}, Type: goldenEventType, Payload: string(payload)}); err != nil {
		settleBeforeGoldenExit(ctx)
		w.failTerminal(liveCtx, task, fmt.Errorf("persist golden check failure: %w", err), models.TaskStateFailedRequiresHuman)
		return false
	}
	settleBeforeGoldenExit(ctx)
	if cycle.Cycle >= w.goldenCycleCap || cycle.Stall >= w.goldenStallCap {
		w.failTerminal(liveCtx, task, fmt.Errorf("golden checks stopped after %d cycles (%d stalled): %s", cycle.Cycle, cycle.Stall, cycle.Feedback), models.TaskStateFailedRequiresHuman)
	} else {
		w.requeue(liveCtx, task, "golden checks failed; feedback will be included in the next attempt")
	}
	return false
}

func goldenSummary(passed, failed int, backend string) string {
	summary := fmt.Sprintf("%d passed, %d failed", passed, failed)
	if backend != "" {
		summary += " (sandbox: " + backend + ")"
	}
	return summary
}

// runGoldenChecks returns how many checks passed, what the others said, and the
// sandbox backend that ran them ("" when none ran). With no usable jail it stops
// at once and returns ErrSandboxUnavailable: that says nothing about the work.
func (w *Worker) runGoldenChecks(ctx context.Context, task models.Task, project models.Project) (passed int, failures []string, backend string, err error) {
	for _, check := range task.GoldenCriteria {
		if verdict, reason := agenthooks.EvaluateCommand(check.CheckCommand); verdict == agenthooks.CommandDeny {
			failures = append(failures, fmt.Sprintf("Criterion: %s\nCheck: %s\nOutput:\n%s", check.Criterion, check.CheckCommand, reason))
			continue
		}
		result, runErr := w.sandbox.Execute(ctx, sandbox.Payload{TaskID: task.ID, ProjectID: task.ProjectID,
			WorkspacePath: project.WorkspacePath, Command: check.CheckCommand,
			EnvVars: sandbox.BuildSandboxEnv(w.sandboxEnvAllowlist, w.sandboxExtraEnv), WallTimeout: w.sandboxWallTimeout})
		if errors.Is(runErr, models.ErrSandboxUnavailable) {
			return passed, failures, backend, runErr
		}
		backend = cmp.Or(result.Backend, backend)
		if runErr == nil && result.Success && result.ExitCode == 0 && !result.TimedOut && result.Err() == nil {
			passed++
			continue
		}
		output := strings.TrimSpace(strings.Join([]string{result.Stdout, result.Stderr, result.FatalError}, "\n"))
		if runErr != nil {
			output += "\n" + runErr.Error()
		}
		output = strings.TrimSpace(output)
		if output == "" {
			output = strings.TrimSpace(result.Output)
		}
		if output == "" {
			output = fmt.Sprintf("exit code %d", result.ExitCode)
		}
		if w.sandboxScrubber != nil {
			output = w.sandboxScrubber.Scrub(output)
		}
		output = (truncation.HeadTailStrategy{HeadRatio: .5}).Truncate(output, 4000)
		failures = append(failures, fmt.Sprintf("Criterion: %s\nCheck: %s\nOutput:\n%s", check.Criterion, check.CheckCommand, output))
	}
	return passed, failures, backend, nil
}

// lateEnd is the context key for when the time a run gets after its deadline ends.
type lateEnd struct{}

// liveContext lets board writes finish after ctx is cancelled, for at most 15s,
// or until the end pastDeadline set.
// Callers must call the returned cancel.
func liveContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		if end, ok := ctx.Value(lateEnd{}).(time.Time); ok {
			return context.WithDeadline(context.WithoutCancel(ctx), end)
		}
		return context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	}
	return ctx, func() {}
}

// pastDeadline is liveContext for a run that hit its task deadline: the attempt
// failed and the board must say so, or the task is run again uncounted (B-126).
// The run gets 15s in all: 10s first, and a call after those are used up gets the
// rest, so a slow step cannot take the time to record its own failure.
// A cancelled run stays dead: a daemon stop or a human comment is not a failure.
// Callers must call the returned cancel.
func pastDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ctx, func() {}
	}
	if ctx.Value(lateEnd{}) != nil {
		return liveContext(ctx)
	}
	end := time.Now().Add(15 * time.Second)
	ctx = context.WithValue(context.WithoutCancel(ctx), lateEnd{}, end)
	return context.WithDeadline(ctx, end.Add(-5*time.Second))
}

func nextGoldenCycle(previous goldenCycle, passed int, failures []string) goldenCycle {
	cycle := goldenCycle{Cycle: previous.Cycle + 1, Best: previous.Best, Stall: previous.Stall, Feedback: strings.Join(failures, "\n\n")}
	if previous.Cycle == 0 || passed > previous.Best {
		cycle.Best = passed
		cycle.Stall = 0
		return cycle
	}
	cycle.Stall++
	return cycle
}

func lastGoldenCycle(events []models.Event) goldenCycle {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == "GOLDEN_CRITERIA_RESET" {
			return goldenCycle{}
		}
		if events[i].Type == goldenEventType {
			var cycle goldenCycle
			if json.Unmarshal([]byte(events[i].Payload), &cycle) == nil {
				return cycle
			}
		}
	}
	return goldenCycle{}
}

// goldenRepairPending keeps a rejected task on an execution path that can
// change its workspace and receive the previous check output.
func (w *Worker) goldenRepairPending(ctx context.Context, task models.Task) bool {
	if len(task.GoldenCriteria) == 0 {
		return false
	}
	events, err := w.store.ListEventsByTask(ctx, task.ID)
	return err != nil || lastGoldenCycle(events).Cycle > 0
}

func (w *Worker) appendGoldenFeedback(ctx context.Context, task models.Task, messages []gateway.PromptMessage) []gateway.PromptMessage {
	events, err := w.store.ListEventsByTask(ctx, task.ID)
	if err != nil {
		return messages
	}
	if feedback := lastGoldenCycle(events).Feedback; feedback != "" {
		messages = append(messages, gateway.PromptMessage{Role: "user", Section: gateway.SectionComments, Content: "The controller's golden checks failed on the previous attempt. Fix the failures:\n" + agenthooks.WrapExternalContent("golden check output", feedback)})
	}
	return messages
}
