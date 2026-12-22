package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	acpsdk "github.com/coder/acp-go-sdk"
)

// Preset is how to run one external agent in the egress jail (T-042): the
// hosts it may reach, how its per-run home is laid out, and the argv that
// starts it there. Where the user's binary and login are, and the model, come
// from the config agent (Launch).
type Preset struct {
	// Command is the agent's name on PATH, for a config that names no executable.
	Command string
	// Binary maps the command found on PATH to the binary the jail runs; nil keeps it.
	Binary func(found string) (string, error)
	// Credentials is the user's login file under their home, for a config that names none.
	Credentials string
	// Allow is the egress allowlist, host:port: the model hosts only.
	// Cold-start downloads stay off it; Home seeds what they would fetch.
	Allow []string
	// Endpoint is the one host loopback port the jail forwards for a model
	// server on this machine (T-073); empty forwards none.
	Endpoint string
	// AuthMethod, when set, is sent to authenticate. opencode and cline sign in outside ACP.
	AuthMethod string
	// ModelOption: session/new reports the model as its "model" config option,
	// so the driver can refuse a session on another (Config.Model).
	ModelOption bool
	// NoUsage: the agent reports no token usage (cline).
	NoUsage bool
	// ModelCheck validates the model an acp agent names before any run; nil
	// accepts any. opencode requires the provider/model shape its login and
	// egress allowlist are named by.
	ModelCheck func(model string) error
	// MCPFromHome: the agent reads agentd's MCP url from its own config (the
	// run's home) rather than from session/new, so a warm process must restart
	// when the url changes (cline). False means session/new serves it, which a
	// warm process already does.
	MCPFromHome bool
	// Tools is how the agent names its tools and their input fields.
	Tools ToolNames
	// QuotaErrors are texts, matched in any case, that mean the agent's
	// provider refused for quota, besides the ones agentd knows (quotaError).
	QuotaErrors []string
	// Home writes the run's home and returns the argv run in the jail. The jail
	// clears the environment, so the argv sets the agent's own variables.
	Home func(Launch) ([]string, error)
}

// Launch is one run of a preset.
type Launch struct {
	Home        string // fresh per run, writable, HOME in the jail
	Executable  string
	Model       string
	Credentials string // the user's login file; only read
	UserHome    string // where seed caches are copied from
	// MCPURL is agentd's MCP server for the run's session, as the jail sees it.
	// Cline reads it from its settings file, not from session/new.
	MCPURL string
	// ModelURL is where the jail serves Preset.Endpoint.
	ModelURL string
}

// Executable is the binary to run: configured, else Command on PATH through Binary.
func (p Preset) Executable(configured string) (string, error) {
	if configured != "" {
		return filepath.Abs(configured)
	}
	found, err := exec.LookPath(p.Command)
	if err != nil {
		return "", fmt.Errorf("acp: %s is not on PATH; set the agent's executable: %w", p.Command, err)
	}
	if p.Binary != nil {
		if found, err = p.Binary(found); err != nil {
			return "", err
		}
	}
	return filepath.Abs(found)
}

// Config is the driver config for one run of p in cwd. The process starts
// with start, once Home has written the run's home for the session's MCP server.
func (p Preset) Config(l Launch, cwd string, readOnly bool, start func(ctx context.Context, cwd string, argv []string, readOnly bool) (*exec.Cmd, error)) Config {
	cfg := Config{Cwd: cwd, ReadOnly: readOnly, AuthMethod: p.AuthMethod, MCPFromHome: p.MCPFromHome, Tools: p.Tools, QuotaErrors: p.QuotaErrors}
	if p.ModelOption {
		cfg.Model = l.Model
	}
	cfg.Command = func(ctx context.Context, cwd string, servers []acpsdk.McpServer) (*exec.Cmd, error) {
		l.MCPURL = agentdURL(servers)
		argv, err := p.Home(l)
		if err != nil {
			return nil, err
		}
		return start(ctx, cwd, argv, readOnly)
	}
	return cfg
}

// agentdURL is the url of agentd's http MCP server among servers, or "".
func agentdURL(servers []acpsdk.McpServer) string {
	for _, s := range servers {
		if s.Http != nil && s.Http.Name == "agentd" {
			return s.Http.Url
		}
	}
	return ""
}

// readLogin decodes the user's login file, which must be a regular file: a link
// at its path could carry another file into the agent-readable home. Errors
// name the file, never its content.
func readLogin(path string, into any) error {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("acp: login %s is a symlink or not a regular file; set the agent's credentials to the real file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("acp: read login %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("acp: login %s is not valid JSON", path)
	}
	return nil
}

// writeHomeFile writes data at rel under home, owner-only: it may hold a login.
func writeHomeFile(home, rel string, data []byte) error {
	path := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func writeHomeJSON(home, rel string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeHomeFile(home, rel, data)
}

// seed copies rel from the user's home into the run's home, when present,
// with its mode: rg must stay executable. It takes no symlink, so a cache path
// that is one cannot copy a host secret into the agent-readable jail home.
func seed(userHome, home, rel string) error {
	if userHome == "" {
		return nil
	}
	src := filepath.Join(userHome, rel)
	info, err := os.Lstat(src)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return err
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("acp: seed %s: %s is a symlink", rel, src)
	case !info.Mode().IsRegular():
		return fmt.Errorf("acp: seed %s: %s is not a regular file", rel, src)
	}
	data, err := os.ReadFile(src)
	if err == nil {
		err = writeHomeFile(home, rel, data)
	}
	if err != nil {
		return err
	}
	return os.Chmod(filepath.Join(home, rel), info.Mode().Perm())
}
