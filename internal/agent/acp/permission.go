package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	acpsdk "github.com/coder/acp-go-sdk"
)

// Permission is one session/request_permission, named the way agentd names a
// builtin tool call, so the same AllowedTools veto and approval gates answer it.
type Permission struct {
	ToolCallID string
	// Kind is the ACP tool kind the agent declared.
	Kind string
	// Tool is agentd's tool for the kind (agent/tools names): bash, read or write.
	Tool string
	// Args is the call's input as JSON in the builtin tool's shape, so the
	// hooks read it as they read a builtin call: {"command": ...} for bash,
	// {path} for read, {path, content} for write.
	Args string
	// Command is what a bash call runs, as read from the raw input.
	Command string
	Title   string
	// unknownPath marks a file call whose path agentd could not read, on an
	// agent that must name one (ToolNames.RequirePath).
	unknownPath bool
}

// Verdict answers a Permission. Suspend means the task is now blocked on a
// human (an approval gate's HITL subtask), so the call stops with ErrSuspended.
type Verdict struct {
	Allow   bool
	Suspend bool
	Reason  string
}

// Permitter answers the permission requests of one call. In agentd it runs the
// task's hooks (worker.ACPPermitter).
type Permitter func(ctx context.Context, p Permission) (Verdict, error)

// toolForKind maps an ACP tool kind onto agentd's tool with the same effect.
// Any other kind (fetch, switch_mode, think, other, which is cline's for MCP
// tools) has no tool a hook could gate.
var toolForKind = map[acpsdk.ToolKind]string{
	acpsdk.ToolKindExecute: "bash",
	acpsdk.ToolKindRead:    "read",
	acpsdk.ToolKindSearch:  "read",
	acpsdk.ToolKindEdit:    "write",
	acpsdk.ToolKindDelete:  "write",
	acpsdk.ToolKindMove:    "write",
}

// packageInstall matches a command that fetches a package to install or run:
// npx-style runners, and the install verbs of the usual package managers,
// after any options (`npm --prefix x install`). It is a tripwire for an agent
// that installs in the open, as cline did (SP-022), not a shell parser: a
// quoted or built-up command passes it, and finds no registry on the egress
// allowlist. Text that only names an install (`echo 'npm install'`) is refused
// too; that errs on the closed side.
var packageInstall = regexp.MustCompile(`(?i)\b(?:npx|pnpx|bunx|uvx|pipx)\b` +
	`|\b(?:npm|pnpm|yarn|bun)` + options + `\s+(?:i|install|add|ci|dlx|exec|x)\b` +
	`|\b(?:pip3?|uv\s+pip|python3?\s+-m\s+pip|poetry|gem)` + options + `\s+(?:install|add)\b|\buv` + options + `\s+(?:add|tool)\b` +
	`|\bgo` + options + `\s+(?:install|get)\b|\bcargo` + options + `\s+(?:install|add)\b` +
	`|\b(?:apt|apt-get|dnf|yum|apk|brew|pacman|zypper)` + options + `\s+(?:install|add|-S)\b`)

// options skips a tool's options, each with an optional value, before its verb.
const options = `(?:\s+[-+]\S*(?:\s+[^-\s]\S*)?)*`

func newPermission(call acpsdk.ToolCallUpdate, names ToolNames) Permission {
	p := Permission{ToolCallID: string(call.ToolCallId)}
	if call.Kind != nil {
		p.Kind = string(*call.Kind)
		p.Tool = toolForKind[*call.Kind]
	}
	if call.Title != nil {
		p.Title = *call.Title
	}
	if raw, err := json.Marshal(call.RawInput); err == nil && call.RawInput != nil {
		p.Args = string(raw)
	}
	if p.Tool == "bash" {
		p.Command = commandOf(call.RawInput, names.CommandFields...)
		args, _ := json.Marshal(map[string]string{"command": p.Command})
		p.Args = string(args)
	}
	return p
}

// decide answers p for one call. Only a call the driver can name reaches the
// Permitter: an unknown kind, or a bash call whose command it cannot read,
// would run under a name no hook gates. Package installs are refused outright,
// since an approve-all client ran `npx -y <unknown package>` (docs/acp-agents.md).
// A read-only session refuses every write, and a no-workspace session refuses
// every call. With no Permitter every call is refused. own reports a verdict
// the driver gave itself, which the Permitter never saw.
func decide(ctx context.Context, permit Permitter, p Permission, readOnly, noWorkspace bool) (v Verdict, own bool) {
	switch {
	case noWorkspace:
		return Verdict{Reason: "the stage has no workspace access"}, true
	case p.Tool == "":
		return Verdict{Reason: fmt.Sprintf("tool kind %q is not one agentd can check", p.Kind)}, true
	case readOnly && p.Tool == "write":
		return Verdict{Reason: "the session is read-only"}, true
	case p.unknownPath:
		return Verdict{Reason: "the path is unknown"}, true
	case p.Tool == "bash" && p.Command == "":
		return Verdict{Reason: "the command is unknown"}, true
	case p.Tool == "bash" && packageInstall.MatchString(p.Command):
		return Verdict{Reason: "package installs are not allowed"}, true
	case permit == nil:
		return Verdict{Reason: "no permission check is configured"}, true
	}
	v, err := permit(ctx, p)
	if err != nil {
		return Verdict{Reason: "permission check failed: " + err.Error()}, true
	}
	return v, false
}

// decideAll answers every part of one request; the first refusal answers it.
// A refusal of the driver's own goes to onRefusal, once (T-087).
func decideAll(ctx context.Context, permit Permitter, perms []Permission, readOnly, noWorkspace bool, onRefusal func(Permission, Verdict)) Verdict {
	var v Verdict
	for _, p := range perms {
		var own bool
		if v, own = decide(ctx, permit, p, readOnly, noWorkspace); !v.Allow || v.Suspend {
			if own && onRefusal != nil {
				onRefusal(p, v)
			}
			return v
		}
	}
	return v
}

// outcome selects allow_once for an allowed call and reject_once for a refused
// one, never an always option: allow_always would let the agent skip every
// later check, and reject_always refuse a later call the hooks would allow.
// With no such option the request is cancelled, which also refuses it.
func outcome(options []acpsdk.PermissionOption, allow bool) acpsdk.RequestPermissionOutcome {
	kind := acpsdk.PermissionOptionKindRejectOnce
	if allow {
		kind = acpsdk.PermissionOptionKindAllowOnce
	}
	for _, option := range options {
		if option.Kind == kind {
			return acpsdk.RequestPermissionOutcome{Selected: &acpsdk.RequestPermissionOutcomeSelected{OptionId: option.OptionId}}
		}
	}
	return acpsdk.RequestPermissionOutcome{Cancelled: &acpsdk.RequestPermissionOutcomeCancelled{}}
}
