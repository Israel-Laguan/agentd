package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestAPIConfig_Defaults(t *testing.T) {
	cfg := APIConfig{
		Address:          defaultAPIAddress,
		MaterializeToken: "",
	}
	if cfg.Address != defaultAPIAddress {
		t.Errorf("Address = %v, want %v", cfg.Address, defaultAPIAddress)
	}
	if cfg.MaterializeToken != "" {
		t.Errorf("MaterializeToken = %v, want empty", cfg.MaterializeToken)
	}
}

func TestAPIConfig_Custom(t *testing.T) {
	cfg := APIConfig{
		Address:          "0.0.0.0:9000",
		MaterializeToken: "secret-token",
	}
	if cfg.Address != "0.0.0.0:9000" {
		t.Errorf("Address = %v, want 0.0.0.0:9000", cfg.Address)
	}
	if cfg.MaterializeToken != "secret-token" {
		t.Errorf("MaterializeToken = %v, want secret-token", cfg.MaterializeToken)
	}
}

func TestDefaultAPIAddress(t *testing.T) {
	if defaultAPIAddress != "127.0.0.1:8765" {
		t.Errorf("defaultAPIAddress = %v, want 127.0.0.1:8765", defaultAPIAddress)
	}
}

func TestBreakerConfig_Defaults(t *testing.T) {
	cfg := BreakerConfig{
		HandoffAfter: defaultBreakerHandoffAfter,
	}
	if cfg.HandoffAfter != 2*time.Minute {
		t.Errorf("HandoffAfter = %v, want 2m", cfg.HandoffAfter)
	}
}

func TestBreakerConfig_Custom(t *testing.T) {
	cfg := BreakerConfig{
		HandoffAfter: 5 * time.Minute,
	}
	if cfg.HandoffAfter != 5*time.Minute {
		t.Errorf("HandoffAfter = %v, want 5m", cfg.HandoffAfter)
	}
}

func TestDiskConfig(t *testing.T) {
	v := viper.New()
	v.SetDefault("disk.free_threshold_percent", defaultDiskFreeThresholdPercent)

	if got := v.GetFloat64("disk.free_threshold_percent"); got != defaultDiskFreeThresholdPercent {
		t.Errorf("expected default %v, got %v", defaultDiskFreeThresholdPercent, got)
	}

	cfg := loadDiskConfig(v)
	if cfg.FreeThresholdPercent != defaultDiskFreeThresholdPercent {
		t.Errorf("expected %v, got %v", defaultDiskFreeThresholdPercent, cfg.FreeThresholdPercent)
	}

	v.Set("disk.free_threshold_percent", 20.0)
	cfg = loadDiskConfig(v)
	if cfg.FreeThresholdPercent != 20.0 {
		t.Errorf("expected 20.0, got %v", cfg.FreeThresholdPercent)
	}
}

func TestHeartbeatConfig_Defaults(t *testing.T) {
	cfg := HeartbeatConfig{
		StaleAfter: defaultHeartbeatStaleAfter,
	}
	if cfg.StaleAfter != 2*time.Minute {
		t.Errorf("StaleAfter = %v, want 2m", cfg.StaleAfter)
	}
}

func TestHeartbeatConfig_Custom(t *testing.T) {
	cfg := HeartbeatConfig{
		StaleAfter: 5 * time.Minute,
	}
	if cfg.StaleAfter != 5*time.Minute {
		t.Errorf("StaleAfter = %v, want 5m", cfg.StaleAfter)
	}
}

const acpAgentYAML = "agents:\n  strong: {kind: acp, preset: opencode, model: opencode/big-pickle}\n  chat: {kind: model, provider: openai}\n"

func TestLoadHealingUpgradeModel(t *testing.T) {
	cfg, err := loadConfigBody(t, acpAgentYAML+"healing:\n  upgrade_model: strong\n  steps: [retry, upgrade_model, split_task, human_handoff]\n")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Healing.Enabled || cfg.Healing.UpgradeModel != "strong" || strings.Join(cfg.Healing.Steps, ",") != "retry,upgrade_model,split_task,human_handoff" {
		t.Fatalf("healing = %+v", cfg.Healing)
	}
}

func TestLoadRefusesAHealingLadderThatCannotWork(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"upgrade to an unknown agent": {"healing:\n  upgrade_model: gpt-4\n", "healing.upgrade_model"},
		"upgrade to a model agent":    {"healing:\n  upgrade_model: chat\n", "healing.upgrade_model"},
		"upgrade step with no agent":  {"healing:\n  steps: [upgrade_model]\n", "needs healing.upgrade_model"},
		"a removed step":              {"healing:\n  steps: [lower_temperature]\n", `unknown step "lower_temperature"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfigBody(t, acpAgentYAML+tc.body); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestLoadIgnoresTheLadderWhenHealingIsDisabled(t *testing.T) {
	if _, err := loadConfigBody(t, acpAgentYAML+"healing:\n  enabled: false\n  upgrade_model: gone\n  steps: [upgrade_model]\n"); err != nil {
		t.Fatalf("Load() error = %v, want none", err)
	}
}

func TestHealingConfig_MaxHealingTasks(t *testing.T) {
	cfg := HealingConfig{
		Enabled:         true,
		MaxHealingTasks: 5,
	}
	if cfg.MaxHealingTasks != 5 {
		t.Errorf("MaxHealingTasks = %v, want 5", cfg.MaxHealingTasks)
	}
}

func TestHealingConfig_MaxHealingTasksDefaultZero(t *testing.T) {
	cfg := HealingConfig{
		Enabled: true,
	}
	if cfg.MaxHealingTasks != 0 {
		t.Errorf("MaxHealingTasks = %v, want 0 (no cap)", cfg.MaxHealingTasks)
	}
}

func TestLoad_BreakerOpenTimeout(t *testing.T) {
	tests := []struct {
		name string
		body string
		want time.Duration
	}{
		{"default", "", 5 * time.Minute},
		{"override", "breaker:\n  open_timeout: \"30s\"\n", 30 * time.Second},
		{"zero falls back to default", "breaker:\n  open_timeout: \"0s\"\n", 5 * time.Minute},
		{"negative falls back to default", "breaker:\n  open_timeout: \"-1m\"\n", 5 * time.Minute},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			homeDir := filepath.Join(t.TempDir(), "agentd")
			if err := os.MkdirAll(homeDir, 0o755); err != nil {
				t.Fatalf("mkdir home: %v", err)
			}
			configPath := filepath.Join(t.TempDir(), "agentd.yaml")
			if err := os.WriteFile(configPath, []byte(tc.body), 0o644); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(LoadOptions{HomeOverride: homeDir, ConfigFile: configPath})
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Breaker.OpenTimeout != tc.want {
				t.Fatalf("Breaker.OpenTimeout = %v, want %v", cfg.Breaker.OpenTimeout, tc.want)
			}
		})
	}
}

func TestLoad_RecoveryCleanWorkspaceOnRecover(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{"default is off", "", false},
		{"explicit on", "recovery:\n  clean_workspace_on_recover: true\n", true},
		{"explicit off", "recovery:\n  clean_workspace_on_recover: false\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			homeDir := filepath.Join(t.TempDir(), "agentd")
			if err := os.MkdirAll(homeDir, 0o755); err != nil {
				t.Fatalf("mkdir home: %v", err)
			}
			configPath := filepath.Join(t.TempDir(), "agentd.yaml")
			if err := os.WriteFile(configPath, []byte(tc.body), 0o644); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(LoadOptions{HomeOverride: homeDir, ConfigFile: configPath})
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Recovery.CleanWorkspaceOnRecover != tc.want {
				t.Fatalf("Recovery.CleanWorkspaceOnRecover = %v, want %v", cfg.Recovery.CleanWorkspaceOnRecover, tc.want)
			}
		})
	}
}

func TestLoadAPIConfig_AllowedHosts(t *testing.T) {
	v := viper.New()
	if got := loadAPIConfig(v).AllowedHosts; len(got) != 0 {
		t.Errorf("AllowedHosts default = %v, want none", got)
	}
	v.Set("api.allowed_hosts", []string{"agentd.internal", "agentd:8765"})
	got := loadAPIConfig(v).AllowedHosts
	if len(got) != 2 || got[0] != "agentd.internal" || got[1] != "agentd:8765" {
		t.Errorf("AllowedHosts = %v", got)
	}
}

func TestLoad_APIUIOrigin(t *testing.T) {
	homeDir := filepath.Join(t.TempDir(), "agentd")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(LoadOptions{HomeOverride: homeDir})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.UIOrigin != "http://localhost:3000" {
		t.Errorf("UIOrigin default = %q, want http://localhost:3000", cfg.API.UIOrigin)
	}
	v := viper.New()
	v.Set("api.ui_origin", "http://board.example:3000")
	if got := loadAPIConfig(v).UIOrigin; got != "http://board.example:3000" {
		t.Errorf("UIOrigin = %q", got)
	}
}

func TestLoad_APISourceRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	homeDir := filepath.Join(t.TempDir(), "agentd")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(LoadOptions{HomeOverride: homeDir})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.SourceRoot != home {
		t.Errorf("SourceRoot default = %q, want the user's home %q", cfg.API.SourceRoot, home)
	}
	v := viper.New()
	v.Set("api.source_root", "~/code")
	if got := loadAPIConfig(v).SourceRoot; got != filepath.Join(home, "code") {
		t.Errorf("SourceRoot = %q, want ~ expanded", got)
	}
	v.Set("api.source_root", "")
	if got := loadAPIConfig(v).SourceRoot; got != "" {
		t.Errorf("SourceRoot = %q, want empty to stay empty", got)
	}
}
