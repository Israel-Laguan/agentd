package acp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestAnEndpointIsOneLoopbackPort(t *testing.T) {
	t.Parallel()
	for _, endpoint := range []string{"127.0.0.1:8080", "[::1]:8080", "localhost:8080"} {
		if p := parseTestAdapter(t, "command: a\nmodel: { endpoint: \""+endpoint+"\" }\n"); p.Endpoint != endpoint {
			t.Errorf("endpoint = %q, want %q", p.Endpoint, endpoint)
		}
	}
}

// The documented local-model adapter loads as it is written, asks before it
// acts, and reaches its model only where the jail serves it (T-073).
func TestTheDocumentedLocalAdapterPointsAtTheForwardedModel(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../../docs/acp-adapters.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(doc), "# ~/.agentd/adapters/opencode-local.yaml\n")
	text, _, closed := strings.Cut(rest, "```")
	if !ok || !closed {
		t.Fatal("docs/acp-adapters.md has no opencode-local example")
	}
	p := parseTestAdapter(t, text)
	if p.Endpoint != "127.0.0.1:8080" || len(p.Allow) != 0 || p.Credentials != "" {
		t.Fatalf("preset = %+v; want the endpoint alone, no host and no login", p)
	}
	argv, err := p.Home(Launch{Home: t.TempDir(), Executable: "/opt/opencode", Model: "local/model", ModelURL: "http://jail:1"})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Model      string
		Permission map[string]string
		Provider   map[string]struct{ Options struct{ BaseURL string } }
	}
	if err := json.Unmarshal([]byte(envOf(argv)["OPENCODE_CONFIG_CONTENT"]), &config); err != nil {
		t.Fatal(err)
	}
	if config.Model != "local/model" || config.Provider["local"].Options.BaseURL != "http://jail:1/v1" || config.Permission["bash"] != "ask" || config.Permission["edit"] != "ask" {
		t.Fatalf("config = %+v", config)
	}
}
