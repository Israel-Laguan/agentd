package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testAdapter = `
command: agent
binary_sibling: .agent
args: [serve, "--home={{home}}"]
egress: ["models.test:443", "[2001:db8::1]:8443"]
auth_method: token
no_usage: true
mcp_from_home: true
model: { reported: true, provider: acme }
login:
  file: .agent/login.json
  under: accounts
  entries: [basic, plus]
  selected_field: active
seed: [.cache/agent/models.json]
files:
  - { path: .agent/mcp.json, json: { servers: [{ name: agentd, url: "{{mcp_url}}" }], on: true } }
  - { path: .agent/rules.md, text: "Use {{login}}.\n" }
env:
  AGENT_MODEL: "{{model}}"
  AGENT_CONFIG: { model: "{{model}}" }
tools: { separator: "_", path_fields: [target], content_fields: [body], command_fields: [script] }
quota_errors: ["Out of fuel"]
`

func parseTestAdapter(t *testing.T, text string) Preset {
	t.Helper()
	p, err := ParseAdapter("acme", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAnAdapterCompilesToAPreset(t *testing.T) {
	t.Parallel()
	p := parseTestAdapter(t, testAdapter)
	want := Preset{
		Command: "agent", Credentials: ".agent/login.json", Allow: []string{"models.test:443", "[2001:db8::1]:8443"},
		AuthMethod: "token", ModelOption: true, NoUsage: true, MCPFromHome: true, QuotaErrors: []string{"Out of fuel"},
		Tools: ToolNames{Separator: "_", PathFields: []string{"target"}, ContentFields: []string{"body"}, CommandFields: []string{"script"}},
	}
	got := p
	got.Binary, got.ModelCheck, got.Home = nil, nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("preset = %+v, want %+v", got, want)
	}
	if p.ModelCheck("acme/m") != nil || p.ModelCheck("other/m") == nil || p.ModelCheck("m") == nil {
		t.Fatal("ModelCheck does not require the declared provider")
	}
}

// The model reaches JSON as one string, whatever it holds: a quote cannot end
// it, and a placeholder inside it is not expanded again.
func TestAnAdapterSendsTheModelAsOneValue(t *testing.T) {
	t.Parallel()
	home, model, argv := runTestAdapter(t)
	if argv[0] != "env" || !slices.Equal(argv[len(argv)-3:], []string{"/opt/.agent", "serve", "--home=" + home}) {
		t.Fatalf("argv = %q", argv)
	}
	var config map[string]string
	if err := json.Unmarshal([]byte(envOf(argv)["AGENT_CONFIG"]), &config); err != nil || len(config) != 1 || config["model"] != model || envOf(argv)["AGENT_MODEL"] != model {
		t.Fatalf("config = %q, %v, env = %q; want the model as it is", config, err, envOf(argv))
	}
}

// runTestAdapter runs testAdapter's home on a login with two of its entries and
// a stranger's, and returns the home, the model and the argv.
func runTestAdapter(t *testing.T) (home, model string, argv []string) {
	t.Helper()
	user, home := t.TempDir(), t.TempDir()
	creds := filepath.Join(user, ".agent/login.json")
	writeFile(t, creds, `{"version": 2, "active": "other", "accounts": {"basic": {"k": "B"}, "plus": {"k": "P"}, "other": {"k": "OTHER"}}}`)
	writeFile(t, filepath.Join(user, ".cache/agent/models.json"), `{}`)
	model = `acme/m", "admin": "{{home}}`
	argv, err := parseTestAdapter(t, testAdapter).Home(Launch{Home: home, Executable: "/opt/.agent", Model: model, Credentials: creds, UserHome: user, MCPURL: "http://jail/mcp/x"})
	if err != nil {
		t.Fatal(err)
	}
	return home, model, argv
}

func TestAnAdapterLaysOutTheHome(t *testing.T) {
	t.Parallel()
	home, _, _ := runTestAdapter(t)
	if got, want := files(t, home), []string{".agent/login.json", ".agent/mcp.json", ".agent/rules.md", ".cache/agent/models.json"}; !slices.Equal(got, want) {
		t.Fatalf("home files = %q, want %q", got, want)
	}
	login := readJSON(t, filepath.Join(home, ".agent/login.json"))
	accounts, _ := login["accounts"].(map[string]any)
	if len(accounts) != 2 || accounts["other"] != nil || login["active"] != "plus" || login["version"] != float64(2) {
		t.Fatalf("login = %v; want basic and plus, active plus, version kept", login)
	}
	server := readJSON(t, filepath.Join(home, ".agent/mcp.json"))["servers"].([]any)[0].(map[string]any)
	if rules, err := os.ReadFile(filepath.Join(home, ".agent/rules.md")); err != nil || string(rules) != "Use plus.\n" || server["url"] != "http://jail/mcp/x" {
		t.Fatalf("rules = %q, %v, server = %v", rules, err, server)
	}
}

func TestAnAdapterWithNoLoginOrEnvRunsTheBareCommand(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	argv, err := parseTestAdapter(t, "command: agent\nargs: [acp]\n").Home(Launch{Home: home, Executable: "/opt/agent"})
	if err != nil || !slices.Equal(argv, []string{"/opt/agent", "acp"}) || len(files(t, home)) != 0 {
		t.Fatalf("argv = %q, %v, files = %q", argv, err, files(t, home))
	}
}

func TestABadAdapterIsRefusedAtLoad(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ text, want string }{
		"empty":                       {"", "empty"},
		"two documents":               {"command: a\n---\ncommand: b\n", "one YAML document"},
		"no command":                  {"args: [acp]\n", "command"},
		"command is a path":           {"command: ./run.sh\n", "command"},
		"unknown field":               {"command: a\nfoo: 1\n", "foo"},
		"a hook script":               {"command: a\nhooks: { pre: ./x.sh }\n", "hooks"},
		"a script to run first":       {"command: a\npre_run: ./x.sh\n", "pre_run"},
		"nested unknown field":        {"command: a\nlogin: { file: l, entries: [e], script: x }\n", "script"},
		"sibling is a path":           {"command: a\nbinary_sibling: ../sh\n", "binary_sibling"},
		"host without a port":         {"command: a\negress: [models.test]\n", "models.test"},
		"host with a bad port":        {"command: a\negress: [\"models.test:https\"]\n", "models.test:https"},
		"wildcard host":               {"command: a\negress: [\"*.test:443\"]\n", "*.test:443"},
		"no host":                     {"command: a\negress: [\":443\"]\n", ":443"},
		"file leaves the home":        {"command: a\nfiles: [{ path: ../x, text: y }]\n", "../x"},
		"absolute file":               {"command: a\nfiles: [{ path: /etc/x, text: y }]\n", "/etc/x"},
		"seed leaves the home":        {"command: a\nseed: [a/../../x]\n", "a/../../x"},
		"login leaves the home":       {"command: a\nlogin: { file: ../l, entries: [e] }\n", "../l"},
		"login with no entries":       {"command: a\nlogin: { file: l }\n", "entries"},
		"selected_field alone":        {"command: a\nlogin: { file: l, entries: [e], selected_field: s }\n", "under"},
		"file with text and json":     {"command: a\nfiles: [{ path: x, text: y, json: {} }]\n", "text or json"},
		"file with neither":           {"command: a\nfiles: [{ path: x }]\n", "text or json"},
		"unknown placeholder":         {"command: a\nargs: [\"{{token}}\"]\n", "{{token}}"},
		"placeholder in nested json":  {"command: a\nenv: { A: { b: [\"{{x}}\"] } }\n", "{{x}}"},
		"placeholder in a key":        {"command: a\nenv: { A: { \"{{home}}\": 1 } }\n", "{{home}}"},
		"login placeholder, no login": {"command: a\nargs: [\"{{login}}\"]\n", "{{login}}"},
		"mcp url not from the home":   {"command: a\nargs: [\"{{mcp_url}}\"]\n", "mcp_from_home"},
		"env name is an option":       {"command: a\nenv: { \"-S\": x }\n", "-S"},
		"env value is a number":       {"command: a\nenv: { A: 1 }\n", "env A"},
		"json with a non-string key":  {"command: a\nenv: { A: { 1: x } }\n", "env A"},
		"model url, no endpoint":      {"command: a\nargs: [\"{{model_url}}\"]\n", "model.endpoint"},
		"endpoint on the LAN":         {"command: a\nmodel: { endpoint: \"192.168.1.5:8080\" }\n", "192.168.1.5:8080"},
		"endpoint by name":            {"command: a\nmodel: { endpoint: \"models.test:8080\" }\n", "models.test:8080"},
		"endpoint on every address":   {"command: a\nmodel: { endpoint: \"0.0.0.0:8080\" }\n", "0.0.0.0:8080"},
		"endpoint without a port":     {"command: a\nmodel: { endpoint: \"127.0.0.1\" }\n", "127.0.0.1"},
		"endpoint is a url":           {"command: a\nmodel: { endpoint: \"http://127.0.0.1:8080\" }\n", "http://127.0.0.1:8080"},
		"separator":                   {"command: a\ntools: { separator: x }\n", "separator"},
		"blank quota text":            {"command: a\nquota_errors: [\" \"]\n", "quota_errors"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseAdapter("acme", []byte(tc.text)); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "acme") {
				t.Fatalf("err = %v; want one naming the adapter and %q", err, tc.want)
			}
		})
	}
}
