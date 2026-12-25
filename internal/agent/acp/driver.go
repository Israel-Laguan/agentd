// Package acp drives an external agent over the Agent Client Protocol (T-042).
// It is one driver for every agent: a preset is data, its command and auth
// method. github.com/coder/acp-go-sdk owns the protocol; this package adds the
// process lifecycle, one session per call on a warm process, the permission
// policy and the error mapping. It holds no board types, so it can move to the
// agent kit (SP-024).
package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"

	acpsdk "github.com/coder/acp-go-sdk"

	"agentd/internal/stage"
)

// ErrProtocolVersion is returned when the agent answers initialize with a
// protocol version other than the one the SDK speaks.
var ErrProtocolVersion = errors.New("acp: protocol version mismatch")

// ErrSuspended is returned when a permission verdict blocked the task on a
// human: the call stopped, and a later call asks again once the human decided.
// The core owns the sentinel (stage), so callers match it without importing acp.
var ErrSuspended = stage.ErrSuspended

// ErrPermissionRefused is returned when the agent ended its turn cancelled
// because agentd refused one of its permissions, as opencode does: the turn
// stopped short of its work, though the agent reported no error. An agent that
// carried on past the refusal and stopped later does not get it.
var ErrPermissionRefused = errors.New("acp: turn ended on a refused permission")

// ErrAccessMismatch names a call that asks for a different workspace access level than the process started with.
var ErrAccessMismatch = errors.New("acp: driver workspace access does not match the request")

// Config is how to start one agent for one workspace.
type Config struct {
	// Cwd is the workspace: the process starts for it and every session opens
	// in it. A warm process is jailed to the workspace it started for, so a
	// Driver never serves another.
	Cwd      string
	ReadOnly bool // the workspace access Command binds; the other level is refused.
	// Command returns the agent process for cwd, not started, living as long
	// as ctx. In agentd it is sandbox.BashExecutor.AgentCommand, so the agent
	// runs in the egress jail with cwd bound. servers are the first call's MCP
	// servers, for an agent that reads them from its own config (cline).
	Command func(ctx context.Context, cwd string, servers []acpsdk.McpServer) (*exec.Cmd, error)
	// AuthMethod, when set, is the method id sent to authenticate after
	// initialize. opencode and cline sign in outside ACP and leave it empty.
	AuthMethod string
	// Model, when set, is the model session/new must report as its "model"
	// config option; a session on any other fails with ErrModelMismatch.
	Model string
	// MCPFromHome, when true, means the agent reads agentd's MCP url from its
	// own config, so a warm process must restart when the url changes; false
	// means session/new serves the url, which a warm process already does.
	MCPFromHome bool
	// Tools is how the agent names its tools and their input fields.
	Tools ToolNames
	// QuotaErrors are further texts that mean a quota refusal, in any case.
	QuotaErrors []string
}

// Request is one call: a new session and one or more prompt turns.
type Request struct {
	// Prompt is plain text: cline accepts no resource blocks.
	Prompt string
	// MCPServers go to session/new.
	MCPServers []acpsdk.McpServer
	// Permit answers the agent's permission requests; nil refuses them all.
	Permit Permitter
	// OnRefusal, when set, sees each refusal the driver makes itself, before
	// or instead of Permit (read-only, package install, unknown call), so an
	// audit can record what Permit never saw.
	OnRefusal func(Permission, Verdict)
	// OnUpdate, when set, sees every session/update of the turn in order.
	OnUpdate func(acpsdk.SessionUpdate)
	// ReadOnly refuses every write the agent asks permission for, before the
	// Permitter. The agent's own writes are the jail's to confine.
	ReadOnly    bool
	NoWorkspace bool // refuse all workspace permissions (AccessNone).
	// Followup, when set, is asked after each turn that ended well: a prompt
	// it returns is another turn in the session, "" ends the call. It must stop.
	Followup func() string
}

// Result is how the call ended. Text is the agent's streamed message, over
// every turn. Usage is the agent's own count, summed over the turns, when it
// reports one (opencode does, cline not). Evidence counts the tool calls that
// completed and changed the workspace, as the agent reported them.
type Result struct {
	SessionID  string
	Text       string
	StopReason acpsdk.StopReason
	Usage      *acpsdk.Usage
	Evidence   int
	// Unverified is why the agent itself says its work is not verified, in the
	// "agenth/unverified" field of an answer's _meta. A later turn that is fine
	// does not clear it, as agentd's follow-up asks only for a report.
	Unverified string
}

// Driver keeps one agent process warm and opens a session on it per Call.
// Calls may run concurrently; a process that died is replaced on the next one.
type Driver struct {
	cfg   Config
	mu    sync.Mutex
	procs map[string]*process
}

// NewDriver returns a Driver that starts its agent on the first Call.
func NewDriver(cfg Config) *Driver {
	return &Driver{cfg: cfg, procs: map[string]*process{}}
}

// Call runs req in a new session. A ctx cancelled mid-prompt sends
// session/cancel and returns ctx's error; the process stays warm.
func (d *Driver) Call(ctx context.Context, req Request) (Result, error) {
	if req.ReadOnly != d.cfg.ReadOnly {
		return Result{}, fmt.Errorf("%w: driver=%t request=%t", ErrAccessMismatch, d.cfg.ReadOnly, req.ReadOnly)
	}
	servers := req.MCPServers
	if servers == nil {
		servers = []acpsdk.McpServer{}
	}
	p, err := d.process(ctx, servers)
	if err != nil {
		return Result{}, err
	}
	created, err := p.conn.NewSession(ctx, acpsdk.NewSessionRequest{Cwd: d.cfg.Cwd, McpServers: servers})
	if err != nil {
		return Result{}, p.fail(ctx, "session/new", err)
	}
	if got := modelOption(created.ConfigOptions); d.cfg.Model != "" && got != d.cfg.Model {
		return Result{}, fmt.Errorf("%w: configured %q, the agent reports %q", ErrModelMismatch, d.cfg.Model, got)
	}
	// shortcut: sessions are never closed (session/close is optional and cline lacks it); close them if a warm agent's memory grows.
	s := p.client.open(ctx, created.SessionId, req)
	defer p.client.close(created.SessionId)
	result := Result{SessionID: string(created.SessionId)}
	for prompt := req.Prompt; ; {
		err := p.turn(ctx, s, prompt, &result)
		if err != nil || req.Followup == nil || result.StopReason != acpsdk.StopReasonEndTurn {
			return result, err
		}
		if prompt = req.Followup(); prompt == "" {
			return result, nil
		}
	}
}

// modelOption is the current value of the session's "model" config option, or "".
func modelOption(options []acpsdk.SessionConfigOption) string {
	for _, o := range options {
		if o.Select != nil && o.Select.Id == "model" {
			return string(o.Select.CurrentValue)
		}
	}
	return ""
}

// Close stops the agent process.
func (d *Driver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, p := range d.procs {
		if p != nil {
			p.kill()
		}
		delete(d.procs, k)
	}
	return nil
}

// process returns the warm process, starting and initializing one for servers
// when there is none or the last one died. An agent that reads its MCP url from
// its own config gets a new process when the url changes, so it does not hold
// the first call's session endpoint.
func (d *Driver) process(ctx context.Context, servers []acpsdk.McpServer) (*process, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := ""
	if d.cfg.MCPFromHome {
		key = agentdURL(servers)
	}
	if p, ok := d.procs[key]; ok && p != nil && !p.dead() {
		return p, nil
	}
	// drop dead entry, killing the orphaned process first: dead() can report
	// death via conn.Done() before exited closes.
	if p, ok := d.procs[key]; ok && p != nil {
		p.kill()
	}
	delete(d.procs, key)
	// evict idle (or dead) entries for other MCP urls so per-session processes
	// do not accumulate; keep any with active sessions.
	for k, op := range d.procs {
		if k == key || op == nil {
			continue
		}
		if op.dead() || op.idle() {
			op.kill()
			delete(d.procs, k)
		}
	}
	p, err := start(d.cfg, servers)
	if err != nil {
		return nil, err
	}
	p.mcpURL = agentdURL(servers)
	if err := p.handshake(ctx, d.cfg.AuthMethod); err != nil {
		p.kill()
		return nil, err
	}
	d.procs[key] = p
	return p, nil
}

func start(cfg Config, servers []acpsdk.McpServer) (*process, error) {
	if cfg.Command == nil {
		return nil, errors.New("acp: no agent command configured")
	}
	ctx, stop := context.WithCancel(context.Background())
	p, err := spawn(ctx, cfg, servers)
	if err != nil {
		stop()
		return nil, err
	}
	p.stop = stop
	return p, nil
}

func spawn(ctx context.Context, cfg Config, servers []acpsdk.McpServer) (*process, error) {
	cmd, err := cfg.Command(ctx, cfg.Cwd, servers)
	if err != nil {
		return nil, fmt.Errorf("acp: agent command: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: agent stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: agent stdout: %w", err)
	}
	tail := &stderrTail{}
	if cmd.Stderr == nil {
		cmd.Stderr = tail
	} else { // a Command that routes stderr itself keeps it, and the tail sees it too
		cmd.Stderr = io.MultiWriter(cmd.Stderr, tail)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("acp: start agent: %w", err)
	}
	p := &process{client: &client{tools: cfg.Tools, sessions: map[acpsdk.SessionId]*session{}}, exited: make(chan struct{}), stderr: tail, quotaErrors: cfg.QuotaErrors}
	p.conn = acpsdk.NewClientSideConnection(p.client, stdin, stdout)
	go func() {
		// Wait closes stdout once the agent exits, so a dying agent's last line
		// may be lost; its call fails on the exit either way.
		p.waitErr = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// handshake runs initialize, pinned to the SDK's protocol version, then
// authenticate when a method is configured.
