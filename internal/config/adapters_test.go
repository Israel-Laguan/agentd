package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mineRoute = "agents:\n  coder: { kind: acp, preset: mine, model: acme/free }\nstages:\n  exec.turn:\n    default: coder\n"

// loadWithAdapter writes text at rel under a fresh home and loads body there.
func loadWithAdapter(t *testing.T, rel, text, body string) (Config, error) {
	t.Helper()
	home := t.TempDir()
	for path, content := range map[string]string{rel: text, "config.yaml": body} {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Load(LoadOptions{HomeOverride: home})
}

func TestLoad_AnAdapterFileNamesAPreset(t *testing.T) {
	const adapter = "command: agent\nmodel: { provider: acme }\n"
	cfg, err := loadWithAdapter(t, "adapters/mine.yaml", adapter, mineRoute)
	if err != nil || cfg.Gateway.Adapters["mine"].Command != "agent" || cfg.Gateway.Routing.Agents["coder"].Preset != "mine" {
		t.Fatalf("Load() = %v, adapters %+v", err, cfg.Gateway.Adapters)
	}
	_, err = loadWithAdapter(t, "adapters/mine.yaml", adapter, strings.Replace(mineRoute, "acme/free", "other/free", 1))
	if err == nil || !strings.Contains(err.Error(), `names provider "other"`) {
		t.Fatalf("Load() = %v; want the adapter's model check at load", err)
	}
}

func TestLoad_AdapterErrors(t *testing.T) {
	const good = "command: agent\n"
	for name, tc := range map[string]struct{ rel, text, body, want string }{
		"a workspace's file is never read": {"projects/p1/adapters/mine.yaml", good, mineRoute, `unknown preset "mine"`},
		"adapters inside projects_dir":     {"adapters/mine.yaml", good, "projects_dir: PLACE\n" + mineRoute, "agents write"},
		"agentd's own API as the model":    {"adapters/mine.yaml", good + "model: { endpoint: \"localhost:8765\" }\n", "", "agentd's own API"},
		"agentd's API on another port":     {"adapters/mine.yaml", good + "model: { endpoint: \"127.0.0.1:9911\" }\n", "api: { address: \"0.0.0.0:9911\" }\n", "agentd's own API"},
		"agentd's API, endpoint padded":    {"adapters/mine.yaml", good + "model: { endpoint: \"127.0.0.1:08765\" }\n", "", "agentd's own API"},
		"agentd's API, address padded":     {"adapters/mine.yaml", good + "model: { endpoint: \"127.0.0.1:9911\" }\n", "api: { address: \"127.0.0.1:09911\" }\n", "agentd's own API"},
		"agentd's API, named port":         {"adapters/mine.yaml", good + "model: { endpoint: \"127.0.0.1:80\" }\n", "api: { address: \"127.0.0.1:http\" }\n", "agentd's own API"},
		"a bad file, even when unrouted":   {"adapters/mine.yaml", "pre_run: x\n", "", "pre_run"},
	} {
		t.Run(name, func(t *testing.T) {
			body := tc.body
			if strings.Contains(body, "PLACE") {
				t.Setenv("AGENTD_PROJECTS_DIR", os.TempDir())
				body = strings.Replace(body, "projects_dir: PLACE\n", "", 1)
			}
			if _, err := loadWithAdapter(t, tc.rel, tc.text, body); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() = %v; want an error naming %q", err, tc.want)
			}
		})
	}
}
