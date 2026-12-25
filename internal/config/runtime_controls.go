package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentd/internal/gateway/route"
	"agentd/internal/paths"

	"github.com/spf13/viper"
)

const defaultAPIAddress = "127.0.0.1:8765"

type APIConfig struct {
	Address string
	// MaterializeToken, when non-empty, requires clients to send the same value
	// in header X-Agentd-Materialize-Token on POST /api/v1/projects/materialize.
	MaterializeToken string
	// AllowedHosts lists Host header values the API accepts besides loopback
	// names (localhost, 127.0.0.1, ::1). An entry without a port matches any
	// port. Set it when clients reach the daemon by another name, for example
	// a compose service name. Anything else is refused to stop DNS rebinding.
	AllowedHosts []string
	// UIOrigin is the web UI's origin (scheme://host:port). The daemon sends
	// CORS headers only to it, accepts browser writes only from it, and lets
	// those writes skip MaterializeToken. Empty trusts no browser origin.
	UIOrigin string
	// SourceRoot is the host directory materialize's source_path must resolve
	// under. Default: the user's home. Empty refuses every source_path.
	SourceRoot string
}

const defaultUIOrigin = "http://localhost:3000"

func setAPIDefaults(v *viper.Viper) {
	v.SetDefault("api.address", defaultAPIAddress)
	v.SetDefault("api.materialize_token", "")
	v.SetDefault("api.ui_origin", defaultUIOrigin)
	if home, err := os.UserHomeDir(); err == nil {
		v.SetDefault("api.source_root", home)
	}
}

func loadAPIConfig(v *viper.Viper) APIConfig {
	return APIConfig{
		Address:          v.GetString("api.address"),
		MaterializeToken: v.GetString("api.materialize_token"),
		AllowedHosts:     v.GetStringSlice("api.allowed_hosts"),
		UIOrigin:         v.GetString("api.ui_origin"),
		SourceRoot:       resolveSourceRoot(v.GetString("api.source_root")),
	}
}

// resolveSourceRoot expands "~/" and makes the path absolute. Empty stays empty,
// which refuses every source_path.
func resolveSourceRoot(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "~") {
		raw = paths.ExpandTildePrefix(raw)
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return abs
	}
	return raw
}

const (
	defaultBreakerHandoffAfter = 2 * time.Minute
	defaultBreakerOpenTimeout  = 5 * time.Minute
)

type BreakerConfig struct {
	HandoffAfter time.Duration
	// OpenTimeout is how long a tripped breaker pauses dispatch before it
	// admits a single probe task. Non-positive values fall back to the default.
	OpenTimeout time.Duration
}

// RecoveryConfig tunes how interrupted tasks are recovered.
type RecoveryConfig struct {
	// CleanWorkspaceOnRecover resets a recovered task's project workspace to its
	// empty starting state at boot, before the task is re-run. Opt-in: the reset
	// refuses (and fails the task) when it cannot restore the project's starting
	// state or would delete another task's output. See docs/architecture/recovery-rerun.md.
	CleanWorkspaceOnRecover bool
}

func loadRecoveryConfig(v *viper.Viper) RecoveryConfig {
	return RecoveryConfig{
		CleanWorkspaceOnRecover: v.GetBool("recovery.clean_workspace_on_recover"),
	}
}

const defaultDiskFreeThresholdPercent = 10.0

type DiskConfig struct {
	FreeThresholdPercent float64
}

func loadDiskConfig(v *viper.Viper) DiskConfig {
	return DiskConfig{FreeThresholdPercent: v.GetFloat64("disk.free_threshold_percent")}
}

const defaultHeartbeatStaleAfter = 2 * time.Minute

type HeartbeatConfig struct {
	StaleAfter time.Duration
}

func loadHeartbeatConfig(v *viper.Viper) HeartbeatConfig {
	return HeartbeatConfig{StaleAfter: v.GetDuration("heartbeat.stale_after")}
}

func loadBreakerConfig(v *viper.Viper) BreakerConfig {
	cfg := BreakerConfig{
		HandoffAfter: v.GetDuration("breaker.handoff_after"),
		OpenTimeout:  v.GetDuration("breaker.open_timeout"),
	}
	if cfg.OpenTimeout <= 0 {
		cfg.OpenTimeout = defaultBreakerOpenTimeout
	}
	return cfg
}

const (
	HealingStepRetry        = "retry"
	HealingStepUpgradeModel = "upgrade_model"
	HealingStepSplitTask    = "split_task"
	HealingStepHumanHandoff = "human_handoff"
)

type HealingConfig struct {
	Enabled              bool
	Steps                []string
	MaxAdjustments       int
	UpgradeModel         string // the acp agent, by its name under agents, that the upgrade_model step runs
	MaxHealingTasks      int
	OutageHandoffEnabled bool
}

func setHealingDefaults(v *viper.Viper) {
	v.SetDefault("healing.enabled", true)
	v.SetDefault("healing.steps", []string{})
	v.SetDefault("healing.max_adjustments", 0)
	v.SetDefault("healing.upgrade_model", "")
	v.SetDefault("healing.max_healing_tasks", 0)
	v.SetDefault("healing.outage_handoff_enabled", true)
}

func loadHealingConfig(v *viper.Viper) HealingConfig {
	return HealingConfig{
		Enabled:              v.GetBool("healing.enabled"),
		Steps:                v.GetStringSlice("healing.steps"),
		MaxAdjustments:       v.GetInt("healing.max_adjustments"),
		UpgradeModel:         strings.TrimSpace(v.GetString("healing.upgrade_model")),
		MaxHealingTasks:      v.GetInt("healing.max_healing_tasks"),
		OutageHandoffEnabled: v.GetBool("healing.outage_handoff_enabled"),
	}
}

// validateHealing refuses a ladder that could not do what it says: an unknown
// step, or an upgrade to something that cannot run a task. A disabled ladder is
// never used, so its settings may be stale.
func validateHealing(cfg HealingConfig, routes route.Table) error {
	if !cfg.Enabled {
		return nil
	}
	if cfg.UpgradeModel != "" && routes.Agents[cfg.UpgradeModel].Kind != route.KindACP {
		return fmt.Errorf("healing.upgrade_model: %q is not an acp agent; give the name of one under agents", cfg.UpgradeModel)
	}
	for _, step := range cfg.Steps {
		switch strings.TrimSpace(step) {
		case HealingStepRetry, HealingStepSplitTask, HealingStepHumanHandoff:
		case HealingStepUpgradeModel:
			if cfg.UpgradeModel == "" {
				return errors.New("healing.steps: the upgrade_model step needs healing.upgrade_model")
			}
		default:
			return fmt.Errorf("healing.steps: unknown step %q (want %s, %s, %s or %s)", step,
				HealingStepRetry, HealingStepUpgradeModel, HealingStepSplitTask, HealingStepHumanHandoff)
		}
	}
	return nil
}
