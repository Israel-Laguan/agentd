package acp

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
)

// writeFile writes content at path, creating its directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}

// files lists every regular file under dir, relative to it.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func envOf(argv []string) map[string]string {
	env := map[string]string{}
	for _, arg := range argv[1:] {
		key, value, ok := strings.Cut(arg, "=")
		if !ok {
			break
		}
		env[key] = value
	}
	return env
}

func TestOpencodePresetRunsACPWithTheModelAndAskRules(t *testing.T) {
	t.Parallel()
	user, home := t.TempDir(), t.TempDir()
	creds := filepath.Join(user, ".local/share/opencode/auth.json")
	writeFile(t, creds, `{"opencode": {"type": "api", "key": "OC-KEY"}, "openrouter": {"type": "api", "key": "OR-KEY"}}`)
	writeFile(t, filepath.Join(user, ".cache/opencode/models.json"), `{}`)

	p := Presets["opencode"]
	argv, err := p.Home(Launch{Home: home, Executable: "/opt/opencode", Model: "opencode/free-1", Credentials: creds, UserHome: user})
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != "env" || !slices.Equal(argv[len(argv)-2:], []string{"/opt/opencode", "acp"}) {
		t.Fatalf("argv = %q", argv)
	}
	var config struct {
		Model      string            `json:"model"`
		Permission map[string]string `json:"permission"`
	}
	if err := json.Unmarshal([]byte(envOf(argv)["OPENCODE_CONFIG_CONTENT"]), &config); err != nil {
		t.Fatalf("OPENCODE_CONFIG_CONTENT: %v", err)
	}
	// The wildcard would ask for reads, and for agentd's own MCP tools too.
	want := map[string]string{"bash": "ask", "edit": "ask"}
	if config.Model != "opencode/free-1" || !maps.Equal(config.Permission, want) {
		t.Fatalf("config = %+v", config)
	}
	if !slices.Equal(p.Allow, []string{"opencode.ai:443"}) || !p.ModelOption || p.NoUsage {
		t.Fatalf("preset = %+v", p)
	}
	got := files(t, home)
	wantFiles := []string{".cache/opencode/models.json", ".local/share/opencode/auth.json"}
	if !slices.Equal(got, wantFiles) {
		t.Fatalf("home files = %q, want %q", got, wantFiles)
	}
	auth := readJSON(t, filepath.Join(home, ".local/share/opencode/auth.json"))
	if len(auth) != 1 || auth["opencode"] == nil {
		t.Fatalf("auth.json keeps %v; want only the model's provider", keys(auth))
	}
}

func TestOpencodePresetRefusesAModelWhoseProviderHasNoLogin(t *testing.T) {
	t.Parallel()
	creds := filepath.Join(t.TempDir(), "auth.json")
	writeFile(t, creds, `{"openrouter": {"type": "api", "key": "OR-KEY"}}`)
	_, err := Presets["opencode"].Home(Launch{Home: t.TempDir(), Model: "opencode/free-1", Credentials: creds})
	if err == nil || strings.Contains(err.Error(), "OR-KEY") {
		t.Fatalf("err = %v; want a refusal that names no secret", err)
	}
}

// runClineHome runs the cline preset on a login file holding cline and another
// provider, and returns the run's home and argv.
func runClineHome(t *testing.T) (string, []string) {
	t.Helper()
	home := t.TempDir()
	creds := filepath.Join(t.TempDir(), "providers.json")
	writeFile(t, creds, `{"version": 1, "lastUsedProvider": "openrouter", "modes": {}, "providers": {
		"cline": {"settings": {"provider": "cline", "model": "paid/default", "auth": {"accessToken": "CL-TOKEN"}}, "tokenSource": "oauth"},
		"openrouter": {"settings": {"provider": "openrouter", "auth": {"apiKey": "OR-KEY"}}}}}`)
	argv, err := Presets["cline"].Home(Launch{Home: home, Executable: "/opt/cline/bin/.cline", Model: "vendor/free-model:free", Credentials: creds, MCPURL: "http://127.0.0.1:3129/mcp/abc"})
	if err != nil {
		t.Fatal(err)
	}
	return home, argv
}

func TestClinePresetWritesItsSettingsAndRulesIntoTheHome(t *testing.T) {
	t.Parallel()
	home, argv := runClineHome(t)
	config := filepath.Join(home, ".cline")
	settings := filepath.Join(config, "data/settings/cline_mcp_settings.json")
	if !slices.Equal(argv[len(argv)-4:], []string{"/opt/cline/bin/.cline", "--acp", "--config", config}) ||
		envOf(argv)["CLINE_MCP_SETTINGS_PATH"] != settings || envOf(argv)["CLINE_MODEL"] != "vendor/free-model:free" ||
		envOf(argv)["CLINE_PROVIDER"] != "cline" {
		t.Fatalf("argv = %q", argv)
	}
	if p := Presets["cline"]; !slices.Equal(p.Allow, []string{"api.cline.bot:443", "data.cline.bot:443"}) || !p.ModelOption || !p.NoUsage {
		t.Fatalf("preset = %+v", p)
	}
	got := files(t, home)
	want := []string{".cline/data/settings/cline_mcp_settings.json", ".cline/data/settings/global-settings.json", ".cline/data/settings/providers.json", ".cline/rules/agentd.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("home files = %q, want %q", got, want)
	}
	// B-124: no permission request covers the provider's web search, so it is off.
	tools, _ := readJSON(t, filepath.Join(config, "data/settings/global-settings.json"))["tools"].(map[string]any)
	if search, _ := tools["web_search"].(map[string]any); search["enabled"] != false {
		t.Fatalf("global-settings.json tools = %v, want web_search off", tools)
	}
	server := readJSON(t, settings)["mcpServers"].(map[string]any)["agentd"].(map[string]any)
	if server["type"] != "streamableHttp" || server["url"] != "http://127.0.0.1:3129/mcp/abc" {
		t.Fatalf("agentd server = %v", server)
	}
	rules, err := os.ReadFile(filepath.Join(config, "rules/agentd.md"))
	if err != nil || !strings.Contains(string(rules), "ask_human") {
		t.Fatalf("rules = %q, %v", rules, err)
	}
}

// The login copy holds cline alone, and keeps the fields cline's schema
// checks as the user's file has them: a changed modes dropped the login.
func TestClinePresetCopiesOnlyItsLoginInTheUsersSchema(t *testing.T) {
	t.Parallel()
	home, _ := runClineHome(t)
	providers := readJSON(t, filepath.Join(home, ".cline/data/settings/providers.json"))
	byName, _ := providers["providers"].(map[string]any)
	if len(byName) != 1 || byName["cline"] == nil || providers["lastUsedProvider"] != "cline" {
		t.Fatalf("providers.json keeps %v, last used %v; want only cline", keys(byName), providers["lastUsedProvider"])
	}
	if modes, ok := providers["modes"].(map[string]any); !ok || len(modes) != 0 || providers["version"] != float64(1) {
		t.Fatalf("providers.json modes %v, version %v; want the user's", providers["modes"], providers["version"])
	}
}

// A ClinePass login is copied next to cline's, whose auth storage it shares,
// and is the one cline uses.
func TestClinePresetPrefersTheClinePassLogin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	creds := filepath.Join(t.TempDir(), "providers.json")
	writeFile(t, creds, `{"version": 1, "lastUsedProvider": "cline", "modes": {}, "providers": {
		"cline": {"settings": {"provider": "cline", "auth": {"accessToken": "CL-TOKEN"}}},
		"cline-pass": {"settings": {"provider": "cline-pass", "auth": {"accessToken": "PASS-TOKEN"}}},
		"openrouter": {"settings": {"provider": "openrouter", "auth": {"apiKey": "OR-KEY"}}}}}`)
	argv, err := Presets["cline"].Home(Launch{Home: home, Model: "cline-free/solar-mini4", Credentials: creds, MCPURL: "http://127.0.0.1:3129/mcp/abc"})
	if err != nil {
		t.Fatal(err)
	}
	if envOf(argv)["CLINE_PROVIDER"] != "cline-pass" {
		t.Fatalf("argv = %q; want CLINE_PROVIDER=cline-pass", argv)
	}
	providers := readJSON(t, filepath.Join(home, ".cline/data/settings/providers.json"))
	byName, _ := providers["providers"].(map[string]any)
	if len(byName) != 2 || byName["cline"] == nil || byName["cline-pass"] == nil || providers["lastUsedProvider"] != "cline-pass" {
		t.Fatalf("providers.json keeps %v, last used %v; want cline and cline-pass, last cline-pass", keys(byName), providers["lastUsedProvider"])
	}
	// Each provider keeps its own credential: the login cline uses is the
	// ClinePass token, not cline's.
	pass, _ := byName["cline-pass"].(map[string]any)
	settings, _ := pass["settings"].(map[string]any)
	auth, _ := settings["auth"].(map[string]any)
	if auth["accessToken"] != "PASS-TOKEN" {
		t.Fatalf("cline-pass auth = %v, want the ClinePass token", pass)
	}
}

func TestClinePresetAcceptsAClinePassOnlyLogin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	creds := filepath.Join(t.TempDir(), "providers.json")
	writeFile(t, creds, `{"version": 1, "lastUsedProvider": "openrouter", "modes": {}, "providers": {
		"cline-pass": {"settings": {"provider": "cline-pass", "auth": {"accessToken": "PASS-TOKEN"}}},
		"openrouter": {"settings": {"provider": "openrouter", "auth": {"apiKey": "OR-KEY"}}}}}`)
	argv, err := Presets["cline"].Home(Launch{Home: home, Model: "cline-free/solar-mini4", Credentials: creds, MCPURL: "http://127.0.0.1:3129/mcp/abc"})
	if err != nil {
		t.Fatal(err)
	}
	if envOf(argv)["CLINE_PROVIDER"] != "cline-pass" {
		t.Fatalf("argv = %q; want CLINE_PROVIDER=cline-pass", argv)
	}
	providers := readJSON(t, filepath.Join(home, ".cline/data/settings/providers.json"))
	byName, _ := providers["providers"].(map[string]any)
	if len(byName) != 1 || byName["cline-pass"] == nil || providers["lastUsedProvider"] != "cline-pass" {
		t.Fatalf("providers.json keeps %v, last used %v; want only cline-pass, last cline-pass", keys(byName), providers["lastUsedProvider"])
	}
}

func TestClinePresetNeedsTheSessionsMCPURL(t *testing.T) {
	t.Parallel()
	creds := filepath.Join(t.TempDir(), "providers.json")
	writeFile(t, creds, `{"providers": {"cline": {"settings": {}}}}`)
	if _, err := Presets["cline"].Home(Launch{Home: t.TempDir(), Model: "m:free", Credentials: creds}); err == nil {
		t.Fatal("cline started with no MCP url; it reads agentd's server only from its settings file")
	}
}

// The cline on PATH is a Node wrapper that writes into ~/.cline; the jail runs
// the compiled binary next to it.
func TestClineExecutableIsTheCompiledBinaryNextToTheWrapper(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir()) // resolve the tempdir: it may be a symlink (macOS)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "pkg/bin/cline"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(dir, "pkg/bin/.cline"), "")
	if err := os.Symlink(filepath.Join(dir, "pkg/bin/cline"), filepath.Join(dir, "cline")); err != nil {
		t.Fatal(err)
	}
	got, err := Presets["cline"].Binary(filepath.Join(dir, "cline"))
	if err != nil || got != filepath.Join(dir, "pkg/bin/.cline") {
		t.Fatalf("Binary = %q, %v", got, err)
	}
}

func TestPresetConfigStartsTheHomesArgvWithTheSessionsMCPURL(t *testing.T) {
	t.Parallel()
	var seen Launch
	var ran []string
	p := Preset{ModelOption: true, Home: func(l Launch) ([]string, error) { seen = l; return []string{"agent", "acp"}, nil }}
	start := func(ctx context.Context, _ string, argv []string, _ bool) (*exec.Cmd, error) {
		ran = argv
		return exec.CommandContext(ctx, "true"), nil
	}
	cfg := p.Config(Launch{Model: "m"}, "/ws", true, start)
	if cfg.Model != "m" || cfg.Cwd != "/ws" || !cfg.ReadOnly {
		t.Fatalf("cfg = %+v", cfg)
	}
	servers := []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Url: "http://jail/mcp/x"}}}
	if _, err := cfg.Command(context.Background(), "/ws", servers); err != nil {
		t.Fatal(err)
	}
	if seen.MCPURL != "http://jail/mcp/x" || !slices.Equal(ran, []string{"agent", "acp"}) {
		t.Fatalf("home saw %+v, ran %q", seen, ran)
	}
}

func keys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }

// cline reports an edit it could not make as completed (B-118).
func TestACallThatStartsCompletedButFailedCountsAsFailed(t *testing.T) {
	t.Parallel()
	c := &client{sessions: map[acpsdk.SessionId]*session{}}
	var got acpsdk.ToolCallStatus
	c.open(context.Background(), "s", Request{OnUpdate: func(u acpsdk.SessionUpdate) { got = u.ToolCall.Status }})
	call := acpsdk.SessionUpdateToolCall{ToolCallId: "p", Kind: acpsdk.ToolKindEdit, Status: acpsdk.ToolCallStatusCompleted, RawOutput: map[string]any{"success": false}}
	if err := c.SessionUpdate(context.Background(), acpsdk.SessionNotification{SessionId: "s", Update: acpsdk.SessionUpdate{ToolCall: &call}}); err != nil || got != acpsdk.ToolCallStatusFailed {
		t.Fatalf("status = %q (%v), want failed", got, err)
	}
}
