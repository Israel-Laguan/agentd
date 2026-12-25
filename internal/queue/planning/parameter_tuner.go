package planning

import (
	"fmt"
	"strings"

	"agentd/internal/config"
)

const (
	HealingStepRetry        = config.HealingStepRetry
	HealingStepUpgradeModel = config.HealingStepUpgradeModel
	HealingStepSplitTask    = config.HealingStepSplitTask
	HealingStepHumanHandoff = config.HealingStepHumanHandoff
)

type HealingActionType string

const (
	HealingActionRetry   HealingActionType = "retry"
	HealingActionUpgrade HealingActionType = "upgrade"
	HealingActionSplit   HealingActionType = "split"
	HealingActionHuman   HealingActionType = "human"
)

// HealingAction is what a failed task does next. Agent is the acp agent that
// runs the next attempt, set only by the upgrade step.
type HealingAction struct {
	Type     HealingActionType
	Agent    string
	StepName string
	Reason   string
}

// ParameterTuner is the healing ladder: one step per failed attempt.
type ParameterTuner struct {
	steps          []string
	maxAdjustments int
	upgradeAgent   string
}

func NewParameterTuner(cfg config.HealingConfig) *ParameterTuner {
	if !cfg.Enabled {
		return nil
	}
	steps := cfg.Steps
	if len(steps) == 0 {
		steps = defaultSteps(cfg.UpgradeModel)
	}
	maxAdjustments := cfg.MaxAdjustments
	if maxAdjustments <= 0 || maxAdjustments > len(steps) {
		maxAdjustments = len(steps)
	}
	return &ParameterTuner{
		steps:          append([]string(nil), steps...),
		maxAdjustments: maxAdjustments,
		upgradeAgent:   cfg.UpgradeModel,
	}
}

// defaultSteps runs the task three times on its own agent, once on the upgrade
// agent when one is configured, then splits it.
func defaultSteps(upgradeAgent string) []string {
	steps := []string{HealingStepRetry, HealingStepRetry}
	if upgradeAgent != "" {
		steps = append(steps, HealingStepUpgradeModel)
	}
	return append(steps, HealingStepSplitTask, HealingStepHumanHandoff)
}

// ForAttempt is the step that follows a task's retryCount-th failure. The next
// attempt still carries that count, so it reads the same step.
func (t *ParameterTuner) ForAttempt(retryCount int) HealingAction {
	if t == nil || retryCount <= 0 {
		return HealingAction{}
	}
	index := retryCount - 1
	if index >= t.maxAdjustments {
		return t.humanAction("healing budget exhausted")
	}
	step := strings.TrimSpace(t.steps[index])
	switch step {
	case HealingStepRetry:
		return HealingAction{Type: HealingActionRetry, StepName: step, Reason: "try again with a note about the failure"}
	case HealingStepUpgradeModel:
		return HealingAction{Type: HealingActionUpgrade, Agent: t.upgradeAgent, StepName: step, Reason: "try a stronger agent"}
	case HealingStepSplitTask:
		return HealingAction{Type: HealingActionSplit, StepName: step, Reason: "split work after repeated failures"}
	case HealingStepHumanHandoff:
		return t.humanAction("automatic healing reached human handoff step")
	default:
		return t.humanAction(fmt.Sprintf("unknown healing step %q", step))
	}
}

func (t *ParameterTuner) humanAction(reason string) HealingAction {
	return HealingAction{Type: HealingActionHuman, StepName: HealingStepHumanHandoff, Reason: reason}
}
