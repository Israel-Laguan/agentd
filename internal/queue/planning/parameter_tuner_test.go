package planning

import (
	"slices"
	"strings"
	"testing"

	"agentd/internal/config"
)

func ladder(t *testing.T, cfg config.HealingConfig, failures int) []string {
	t.Helper()
	cfg.Enabled = true
	tuner := NewParameterTuner(cfg)
	var steps []string
	for i := 1; i <= failures; i++ {
		steps = append(steps, tuner.ForAttempt(i).StepName)
	}
	return steps
}

func TestDefaultLadder(t *testing.T) {
	want := []string{"retry", "retry", "split_task", "human_handoff", "human_handoff"}
	if got := ladder(t, config.HealingConfig{}, 5); !slices.Equal(got, want) {
		t.Fatalf("ladder = %v, want %v", got, want)
	}
	want = []string{"retry", "retry", "upgrade_model", "split_task", "human_handoff"}
	if got := ladder(t, config.HealingConfig{UpgradeModel: "strong"}, 5); !slices.Equal(got, want) {
		t.Fatalf("ladder with an upgrade agent = %v, want %v", got, want)
	}
}

func TestCustomLadderAndMaxAdjustments(t *testing.T) {
	steps := []string{HealingStepSplitTask, HealingStepRetry}
	want := []string{"split_task", "retry", "human_handoff"}
	for _, limit := range []int{0, 10} { // unset and too high both mean the whole ladder
		if got := ladder(t, config.HealingConfig{Steps: steps, MaxAdjustments: limit}, 3); !slices.Equal(got, want) {
			t.Fatalf("max_adjustments %d: ladder = %v, want %v", limit, got, want)
		}
	}
	want = []string{"split_task", "human_handoff"}
	if got := ladder(t, config.HealingConfig{Steps: steps, MaxAdjustments: 1}, 2); !slices.Equal(got, want) {
		t.Fatalf("max_adjustments 1: ladder = %v, want %v", got, want)
	}
}

func TestUpgradeActionNamesTheAgent(t *testing.T) {
	tuner := NewParameterTuner(config.HealingConfig{Enabled: true, UpgradeModel: "strong"})
	if a := tuner.ForAttempt(3); a.Type != HealingActionUpgrade || a.Agent != "strong" {
		t.Fatalf("action = %+v, want an upgrade to strong", a)
	}
	if a := tuner.ForAttempt(2); a.Agent != "" {
		t.Fatalf("a plain retry names agent %q", a.Agent)
	}
}

func TestNoLadderNoAction(t *testing.T) {
	if got := NewParameterTuner(config.HealingConfig{Enabled: false}); got != nil {
		t.Fatalf("NewParameterTuner(disabled) = %v, want nil", got)
	}
	var disabled *ParameterTuner
	if a := disabled.ForAttempt(1); a.Type != "" {
		t.Fatalf("disabled action = %+v, want empty", a)
	}
	if a := NewParameterTuner(config.HealingConfig{Enabled: true}).ForAttempt(0); a.Type != "" {
		t.Fatalf("action before any failure = %+v, want empty", a)
	}
}

func TestUnknownStepGoesToAHuman(t *testing.T) {
	tuner := NewParameterTuner(config.HealingConfig{Enabled: true, Steps: []string{"bogus_step"}})
	if a := tuner.ForAttempt(1); a.Type != HealingActionHuman || !strings.Contains(a.Reason, "unknown healing step") {
		t.Fatalf("action = %+v", a)
	}
}
