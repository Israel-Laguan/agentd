package config

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

// removedKey is a config key this build no longer reads. Viper ignores unknown
// keys, so a user's old setting would stop working without a word.
// Replacement names the key that now does its job; it is empty when none does.
type removedKey struct {
	Key         string
	Replacement string
	Nested      bool
}

// removedKeys is the one table of keys that Load refuses. A PR that removes a
// key adds it here, so the error names what replaces it.
var removedKeys = []removedKey{
	{Key: "agentic.context_warning_threshold"},
	{Key: "agentic.tool_failure_streak"},
	{Key: "agentic.topic_guard", Nested: true},
	{Key: "agentic.tool_rate_limits", Nested: true},
	{Key: "agentic.review", Nested: true},
	{Key: "agentic.skills", Nested: true},
	{Key: "agentic.file_context", Nested: true},
	{Key: "agentic.planning", Nested: true},
	{Key: "agentic.tool_credentials", Nested: true},
	{Key: "queue.max_tool_iterations"},
	{Key: "queue.agentic_truncator_max"},
	{Key: "queue.agentic_character_budget"},
	{Key: "queue.agentic_context", Nested: true},
	{Key: "tiered", Nested: true},
	{Key: "plugins", Nested: true},
	{Key: "agentic.capability_routing", Nested: true},
	{Key: "agentic.model_routing", Nested: true},
	{Key: "gateway.role_models", Replacement: "stages (routes keyed by purpose) and agents", Nested: true},
	{Key: "healing.strategy", Replacement: "healing.steps"},
	{Key: "healing.upgrade_provider", Replacement: "healing.upgrade_model (the name of an acp agent)"},
	{Key: "healing.context_multiplier"},
	{Key: "queue.legacy.max_breakdown_depth", Replacement: "queue.split.max_depth"},
	{Key: "queue.legacy.max_subtasks_per_breakdown", Replacement: "queue.split.max_subtasks"},
	{Key: "queue.legacy.preflight_score"},
	{Key: "queue.legacy.reject_score"},
	{Key: "queue.legacy.max_description_len"},
}

// checkRemovedKeys fails when the config sets a removed key in the config file,
// the process environment or a .env file. Reading file keys directly preserves
// explicit nulls without mistaking compiled defaults for user settings.
func checkRemovedKeys(v *viper.Viper, process, dotenv map[string]string) error {
	fileKeys, err := configuredFileKeys(v.ConfigFileUsed())
	if err != nil {
		return fmt.Errorf("%w: read config keys: %w", ErrConfigRead, err)
	}
	var problems []string
	for _, r := range removedKeys {
		envName := envPrefix + "_" + strings.ToUpper(strings.ReplaceAll(r.Key, ".", "_"))
		_, inProcess := process[envName]
		_, inDotEnv := dotenv[envName]
		inNestedProcess := r.Nested && hasEnvPrefix(process, envName+"_")
		inNestedDotEnv := r.Nested && hasEnvPrefix(dotenv, envName+"_")
		if fileKeys[r.Key] || inProcess || inDotEnv || inNestedProcess || inNestedDotEnv {
			problems = append(problems, r.problem())
		}
	}
	problems = append(problems, unknownRemovedQueueAgentic(fileKeys, process, dotenv)...)
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("%w: removed config key: %s", ErrConfigRead, strings.Join(problems, "; "))
}

func configuredFileKeys(path string) (map[string]bool, error) {
	keys := make(map[string]bool)
	if path == "" {
		return keys, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	collectConfigKeys(keys, "", values)
	return keys, nil
}

func collectConfigKeys(keys map[string]bool, prefix string, values map[string]any) {
	for key, value := range values {
		key = strings.ToLower(key)
		if prefix != "" {
			key = prefix + "." + key
		}
		// A dotted leaf such as "agentic.topic_guard.enabled" also sets its
		// ancestors, so nested removed keys match however the file spells them.
		for i := 0; i < len(key); i++ {
			if key[i] == '.' {
				keys[key[:i]] = true
			}
		}
		keys[key] = true
		if nested, ok := value.(map[string]any); ok {
			collectConfigKeys(keys, key, nested)
		}
	}
}

func unknownRemovedQueueAgentic(fileKeys map[string]bool, process, dotenv map[string]string) []string {
	var problems []string
	for key := range fileKeys {
		if strings.HasPrefix(key, "queue.agentic_") && !knownRemovedQueueAgentic(key) {
			problems = append(problems, fmt.Sprintf("%s is not a supported key; the queue.agentic_* settings were removed, delete it", key))
		}
	}
	for _, values := range []map[string]string{process, dotenv} {
		for name := range values {
			if strings.HasPrefix(name, "AGENTD_QUEUE_AGENTIC_") && !knownRemovedQueueAgenticEnv(name) {
				problems = append(problems, fmt.Sprintf("%s is not a supported setting; the queue.agentic_* settings were removed, delete it", name))
			}
		}
	}

	return problems
}

func knownRemovedQueueAgentic(key string) bool {
	for _, r := range removedKeys {
		if strings.HasPrefix(r.Key, "queue.agentic_") && (key == r.Key || r.Nested && strings.HasPrefix(key, r.Key+".")) {
			return true
		}
	}
	return false
}

func knownRemovedQueueAgenticEnv(name string) bool {
	for _, r := range removedKeys {
		if !strings.HasPrefix(r.Key, "queue.agentic_") {
			continue
		}
		env := envPrefix + "_" + strings.ToUpper(strings.ReplaceAll(r.Key, ".", "_"))
		if name == env || r.Nested && strings.HasPrefix(name, env+"_") {
			return true
		}
	}
	return false
}

func hasEnvPrefix(values map[string]string, prefix string) bool {
	for name := range values {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func (r removedKey) problem() string {
	if r.Replacement == "" {
		return fmt.Sprintf("%s was removed and has no replacement; delete it", r.Key)
	}
	return fmt.Sprintf("%s was removed; use %s instead", r.Key, r.Replacement)
}
