package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRemovedHarnessKeys(t *testing.T) {
	cases := []struct{ key, body string }{
		{"agentic.context_warning_threshold", "agentic:\n  context_warning_threshold: 0.5\n"},
		{"agentic.tool_failure_streak", "agentic:\n  tool_failure_streak: 2\n"},
		{"agentic.topic_guard", "agentic:\n  topic_guard: {enabled: true}\n"},
		{"agentic.tool_rate_limits", "agentic:\n  tool_rate_limits: {bash: 5}\n"},
		{"agentic.topic_guard", "agentic.topic_guard.enabled: true\n"},
		{"agentic.review", "agentic:\n  review: {enabled: true}\n"},
		{"agentic.skills", "agentic:\n  skills: {top_k: 3}\n"},
		{"agentic.file_context", "agentic:\n  file_context: {enabled: true}\n"},
		{"agentic.planning", "agentic:\n  planning: {complexity_threshold: 5}\n"},
		{"agentic.tool_credentials", "agentic:\n  tool_credentials: {github: GH_TOKEN}\n"},
		{"queue.max_tool_iterations", "queue:\n  max_tool_iterations: 5\n"},
		{"queue.agentic_truncator_max", "queue:\n  agentic_truncator_max: 5\n"},
		{"queue.agentic_character_budget", "queue:\n  agentic_character_budget: 5000\n"},
		{"queue.agentic_context", "queue:\n  agentic_context: {anchor_budget: 100}\n"},
		{"queue.agentic_unknown", "queue:\n  agentic_unknown: true\n"},
		{"tiered", "tiered:\n  enabled: true\n"},
		{"healing.strategy", "healing:\n  strategy: increase_effort\n"},
		{"healing.upgrade_provider", "healing:\n  upgrade_provider: openai\n"},
		{"healing.context_multiplier", "healing:\n  context_multiplier: 2.0\n"},
		{"plugins", "plugins:\n  enabled: true\n"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			_, err := loadConfigBody(t, tc.body)
			if err == nil || !errors.Is(err, ErrConfigRead) || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("Load() error = %v, want removed key %s", err, tc.key)
			}
		})
	}
}

func TestRemovedHarnessKeysFromEnvironment(t *testing.T) {
	for _, tc := range []struct{ env, key string }{
		{"AGENTD_QUEUE_MAX_TOOL_ITERATIONS", "queue.max_tool_iterations"},
		{"AGENTD_QUEUE_AGENTIC_CONTEXT_WORKING_BUDGET", "queue.agentic_context"},
		{"AGENTD_QUEUE_AGENTIC_UNKNOWN", "AGENTD_QUEUE_AGENTIC_UNKNOWN"},
		{"AGENTD_AGENTIC_TOOL_CREDENTIALS_GITHUB", "agentic.tool_credentials"},
		{"AGENTD_TIERED_ENABLED", "tiered"},
		{"AGENTD_PLUGINS_ENABLED", "plugins"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv(tc.env, "")
			_, err := loadConfigBody(t, "")
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("Load() error = %v, want removed key %s", err, tc.key)
			}
		})
	}
}

func TestRemovedHarnessKeyFromDotEnv(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("AGENTD_TIERED_CONTEXT_PACK_MAX_PATHS=5\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	_, err := Load(LoadOptions{HomeOverride: home})
	if err == nil || !strings.Contains(err.Error(), "tiered") {
		t.Fatalf("Load() error = %v, want removed tiered key", err)
	}
}

func TestRetainedAgenticControlsLoad(t *testing.T) {
	cfg, err := loadConfigBody(t, "agentic:\n  approval_gates: {enabled: true}\n  audit: {enabled: true}\n  scheduler: {enabled: false}\n  batching: {enabled: true, max_batch_size: 3}\n  tool_manifest: {enabled: true}\n")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Agentic.ApprovalGates.Enabled || !cfg.Agentic.Audit.Enabled || !cfg.Agentic.Batching.Enabled || cfg.Agentic.Batching.MaxBatchSize != 3 || !cfg.Agentic.ToolManifest.Enabled {
		t.Fatalf("retained controls = %+v", cfg.Agentic)
	}
}

func TestDevelopmentProfilesLoad(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot(t), "devenv", "agentd", "config*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("development configs = %v, %v", paths, err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if _, err := Load(LoadOptions{HomeOverride: t.TempDir(), ConfigFile: path}); err != nil {
				t.Fatalf("Load(%s): %v", path, err)
			}
		})
	}
}

func TestRemovedHarnessKeyPresentWithEmptyValue(t *testing.T) {
	for _, body := range []string{"tiered: {}\n", "tiered: null\n", "queue:\n  agentic_context: {}\n"} {
		t.Run(strings.TrimSpace(body), func(t *testing.T) {
			if _, err := loadConfigBody(t, body); err == nil {
				t.Fatalf("Load() accepted removed key in %q", body)
			}
		})
	}
}
