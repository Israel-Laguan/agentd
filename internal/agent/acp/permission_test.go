package acp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

// recorder is a Permitter that answers with verdict and keeps what it saw.
type recorder struct {
	verdict Verdict
	mu      sync.Mutex
	seen    []Permission
}

func (r *recorder) permit(_ context.Context, p Permission) (Verdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, p)
	return r.verdict, nil
}

func (r *recorder) calls() []Permission {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Permission(nil), r.seen...)
}

func askStep(kind acpsdk.ToolKind, rawInput any) fakeagent.Step {
	return fakeagent.Step{Permission: &fakeagent.Permission{Kind: kind, Title: "tool", RawInput: rawInput}}
}

var goTest = map[string]any{"command": "go test ./..."}

func TestPermissionApprovedByTheHooksAllowsOnce(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	r, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit}, askStep(acpsdk.ToolKindExecute, goTest))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	// Never allow_always: the agent would stop asking, and the next call would
	// skip the hooks.
	if r.Text != "permission: allow_once" {
		t.Fatalf("text = %q; want allow_once picked", r.Text)
	}
	seen := hooks.calls()
	if len(seen) != 1 || seen[0].Tool != "bash" || seen[0].Command != "go test ./..." || seen[0].Args != `{"command":"go test ./..."}` {
		t.Fatalf("hooks saw %+v; want one bash call with its command and raw arguments", seen)
	}
}

// The hooks read a bash call's command from {"command": ...}, the builtin bash
// tool's input, so a cline string or list reaches them in that shape.
func TestBashArgsTakeTheBuiltinShape(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit}, askStep(acpsdk.ToolKindExecute, []any{"go vet ./...", "go test ./..."}))
	if seen := hooks.calls(); err != nil || len(seen) != 1 || seen[0].Args != `{"command":"go vet ./...\ngo test ./..."}` {
		t.Fatalf("err = %v, hooks saw %+v; want Args as {\"command\": ...}", err, seen)
	}
}

// The hooks check agentd's read and write inputs, {path} and {path, content}.
// opencode's edit sends filePath, oldString and newString (live smoke,
// 2026-11-05), which the schema check refused as a write without content.
func TestFileArgsTakeTheBuiltinShape(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit},
		askStep(acpsdk.ToolKindEdit, map[string]any{"filePath": "main.go", "oldString": "a", "newString": "b"}),
		askStep(acpsdk.ToolKindRead, map[string]any{"path": "go.mod"}))
	seen := hooks.calls()
	if err != nil || len(seen) != 2 || seen[0].Args != `{"content":"b","path":"main.go"}` || seen[1].Args != `{"path":"go.mod"}` {
		t.Fatalf("err = %v, hooks saw %+v; want agentd's write and read shapes", err, seen)
	}
}

// cline's read_files names several files in one request, in several shapes;
// each path is a read the hooks check, and one refusal refuses the request.
func TestEveryPathOfAMultiFileReadPassesTheHooks(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit},
		askStep(acpsdk.ToolKindRead, map[string]any{"files": []any{map[string]any{"path": "/ws/a.go", "start_line": 1}, "/ws/b.go"}}),
		askStep(acpsdk.ToolKindRead, []any{"/ws/c.go"}),
		// cline's search_codebase names no path: it searches the workspace.
		askStep(acpsdk.ToolKindSearch, map[string]any{"queries": []any{"CountWords"}}))
	var args []string
	for _, p := range hooks.calls() {
		args = append(args, p.Args)
	}
	want := []string{`{"path":"/ws/a.go"}`, `{"path":"/ws/b.go"}`, `{"path":"/ws/c.go"}`, `{"path":"."}`}
	if err != nil || !slices.Equal(args, want) {
		t.Fatalf("err = %v, hooks saw %q; want %q", err, args, want)
	}
}

// A write that names several files carries each one's own content, so the
// credential check sees what every file would get (T-076, PR 185 review).
func TestEachFileOfABatchedWriteCarriesItsOwnContent(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit},
		askStep(acpsdk.ToolKindEdit, map[string]any{"files": []any{
			map[string]any{"path": "a.env", "content": "AKIAEXAMPLE"},
			map[string]any{"path": "b.go", "new_string": "package b"},
		}}))
	var args []string
	for _, p := range hooks.calls() {
		args = append(args, p.Args)
	}
	want := []string{`{"content":"AKIAEXAMPLE","path":"a.env"}`, `{"content":"package b","path":"b.go"}`}
	if err != nil || !slices.Equal(args, want) {
		t.Fatalf("err = %v, hooks saw %q; want %q", err, args, want)
	}
}

// cline asks before every tool, its MCP tools as kind other titled
// server__tool (live smoke, 2026-11-05). agentd's own server's tools are
// allowed with no hook, in a no-workspace session too; another server's are not.
func TestOwnMCPToolsAreAllowedAndOthersRefused(t *testing.T) {
	t.Parallel()
	own := []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Type: "http", Url: "http://x", Headers: []acpsdk.HttpHeader{}}}}
	ask := func(title string) fakeagent.Step {
		return fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindOther, Title: title, RawInput: map[string]any{}}}
	}
	r, err := call(t, fakeDriver(t, Config{}), Request{MCPServers: own, NoWorkspace: true}, ask("agentd__report_outcome"))
	if err != nil || r.Text != "permission: allow_once" {
		t.Fatalf("agentd's own tool: %q, %v; want it allowed once", r.Text, err)
	}
	r, err = call(t, fakeDriver(t, Config{}), Request{MCPServers: own}, ask("composio__search_tools"))
	if err != nil || r.Text != "permission: reject_once" {
		t.Fatalf("another server's tool: %q, %v; want it rejected", r.Text, err)
	}
}

// A request for a call the agent named first may omit its input too; the
// hooks check the input the start recorded (T-076, PR 194 review).
func TestPermissionRequestMergesRecordedRawInput(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindEdit, CallID: "call-1", Title: "write",
			RawInput: map[string]any{"path": "a.env", "content": "AKIAEXAMPLE"}}})
	seen := hooks.calls()
	if err != nil || len(seen) != 1 || seen[0].Args != `{"content":"AKIAEXAMPLE","path":"a.env"}` {
		t.Fatalf("err = %v, hooks saw %+v; want the recorded path and content", err, seen)
	}
}

// An agent can name a call with kind other in its start, then request
// permission for it with the title but no kind (ToolCallUpdate.Kind is
// optional). The driver merges the recorded kind before ownTool, so the call
// reaches the driver instead of being refused as unknown.
func TestPermissionRequestOmitsKindAndUsesRecorded(t *testing.T) {
	t.Parallel()
	own := []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Type: "http", Url: "http://x", Headers: []acpsdk.HttpHeader{}}}}
	// The agent names the call as kind other in its start and asks permission
	// with the title only; the driver must merge the recorded kind.
	r, err := call(t, fakeDriver(t, Config{}), Request{MCPServers: own},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindOther, CallID: "call-1", Title: "agentd__report_outcome"}})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if r.Text != "permission: allow_once" {
		t.Fatalf("text = %q; want the own tool allowed once from the recorded kind", r.Text)
	}
	// Without the merge, the same request is refused as an unknown kind.
	r, err = call(t, fakeDriver(t, Config{}), Request{MCPServers: own},
		fakeagent.Step{Permission: &fakeagent.Permission{Title: "agentd__report_outcome"}})
	if err != nil || r.Text != "permission: reject_once" {
		t.Fatalf("no recorded kind: %q, %v; want it refused", r.Text, err)
	}
}

// cline 3.0.74 appends the arguments to the title and renames dotted tools
// with a hash (live, SP-029). Those names pass; lookalikes do not.
func TestOwnToolNamesAsCline3Sends(t *testing.T) {
	t.Parallel()
	own := []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Type: "http", Url: "http://x", Headers: []acpsdk.HttpHeader{}}}}
	for title, want := range map[string]bool{
		`agentd__report_outcome: {"outcome":"completed"}`: true,
		"agentd__get_context: {}":                         true,
		"agentd__remember: {}":                            true,
		"agentd__board_list_projects_eac0b1bb":            true,
		"agentd__board_list_tasks_18b7ab84: {}":           true,
		"agentd__report_outcome_eac0b1bb":                 false, // only dotted tools get a hash
		"agentd__report_outcomex: {}":                     false,
		"agentd__report_outcome:{}":                       false,
		"agentd__board_list_tasks_18b7ab84x":              false,
		"agentd__board_list_tasks_18B7AB84":               false,
		"agentd__board_list_tasks_18b7ab8":                false,
		"agentd__board_list_tasks":                        false,
		"agentd__board_delete_task_18b7ab84":              false,
		"evil__board_list_tasks_18b7ab84":                 false,
		"agentd__board.list_tasks_18b7ab84":               false,
	} {
		if got := ownTool(Permission{Kind: string(acpsdk.ToolKindOther), Title: title}, own); got != want {
			t.Errorf("ownTool(%q) = %t; want %t", title, got, want)
		}
	}
	if ownTool(Permission{Kind: string(acpsdk.ToolKindOther), Title: "agentd__report_outcome: {}"}, nil) {
		t.Error("own tool allowed with no agentd server attached")
	}
	// Only kind other names an MCP tool: a fetch, switch_mode, think or
	// unset-kind call titled like an agentd tool must still reach decide.
	for _, kind := range []acpsdk.ToolKind{
		acpsdk.ToolKindFetch, acpsdk.ToolKindSwitchMode, acpsdk.ToolKindThink, "",
	} {
		if ownTool(Permission{Kind: string(kind), Title: "agentd__report_outcome"}, own) {
			t.Errorf("ownTool(kind %q) = true, want false so decide can refuse it", kind)
		}
	}
}

func TestPermissionDeniedByTheHooksRejects(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Reason: "tool \"write\" is not in this profile's allowed_tools"}}
	r, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit}, askStep(acpsdk.ToolKindEdit, map[string]any{"path": "main.go"}))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if r.Text != "permission: reject_once" {
		t.Fatalf("text = %q; want the call rejected", r.Text)
	}
	if seen := hooks.calls(); len(seen) != 1 || seen[0].Tool != "write" {
		t.Fatalf("hooks saw %+v; want one write call", seen)
	}
}

func TestRememberIsAWorkspaceIndependentSessionTool(t *testing.T) {
	for _, noWorkspace := range []bool{false, true} {
		hooks := &recorder{verdict: Verdict{Reason: "denied"}}
		req := Request{ReadOnly: true, NoWorkspace: noWorkspace, Permit: hooks.permit,
			MCPServers: []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd", Type: "http", Url: "http://localhost", Headers: []acpsdk.HttpHeader{}}}}}
		step := fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindOther, Title: "agentd__remember: {}"}}
		r, err := call(t, fakeDriver(t, Config{ReadOnly: true}), req, step)
		if err != nil || r.Text != "permission: allow_once" || len(hooks.calls()) != 0 {
			t.Fatalf("noWorkspace=%v: result=%q err=%v hooks=%v", noWorkspace, r.Text, err, hooks.calls())
		}
	}
}

// opencode answers a rejected permission by ending the turn cancelled, with no
// error (live, v2.2.5). That turn did not do its work, so the call fails.
func TestTurnEndedAfterARefusalFails(t *testing.T) {
	t.Parallel()
	d := fakeDriver(t, Config{})
	hooks := &recorder{verdict: Verdict{Reason: "tool \"bash\" is not in this profile's allowed_tools"}}
	r, err := call(t, d, Request{Permit: hooks.permit}, askStep(acpsdk.ToolKindExecute, goTest), fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	if !errors.Is(err, ErrPermissionRefused) || !strings.Contains(err.Error(), "allowed_tools") || r.StopReason != acpsdk.StopReasonCancelled {
		t.Fatalf("err = %v, stop = %q; want ErrPermissionRefused naming the hook's reason, and the stop reason kept", err, r.StopReason)
	}
	silent := &recorder{verdict: Verdict{}}
	_, err = call(t, d, Request{Permit: silent.permit}, askStep(acpsdk.ToolKindExecute, goTest), fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	if !errors.Is(err, ErrPermissionRefused) {
		t.Fatalf("refusal with no reason: err = %v; want ErrPermissionRefused", err)
	}
	_, err = call(t, d, Request{}, fakeagent.Step{Stop: acpsdk.StopReasonCancelled})
	if err == nil || errors.Is(err, ErrPermissionRefused) {
		t.Fatalf("agent cancelled with no refusal: err = %v; want a plain failure", err)
	}
}

// Both orders are from the real agents (B-117). cline reports the refused call
// failed and goes on, so a later stop is not the refusal's. opencode finishes the
// answer's other calls first and reports the refused one failed as the turn ends.
func TestARefusalIsForgottenOnlyOnceTheAgentCarriedOn(t *testing.T) {
	t.Parallel()
	next := acpsdk.StartToolCall("next", "read")
	failed := acpsdk.UpdateToolCall("refused", acpsdk.WithUpdateStatus(acpsdk.ToolCallStatusFailed))
	for agent, tc := range map[string]struct {
		updates []acpsdk.SessionUpdate
		want    string
	}{
		"cline":    {[]acpsdk.SessionUpdate{failed, next}, ""},
		"opencode": {[]acpsdk.SessionUpdate{next, failed}, "not allowed"},
	} {
		c := &client{sessions: map[acpsdk.SessionId]*session{}}
		s := c.open(context.Background(), "s", Request{Permit: (&recorder{verdict: Verdict{Reason: "not allowed"}}).permit})
		ask := acpsdk.ToolCallUpdate{ToolCallId: "refused", Kind: acpsdk.Ptr(acpsdk.ToolKindExecute), RawInput: goTest}
		if _, err := c.RequestPermission(context.Background(), acpsdk.RequestPermissionRequest{SessionId: "s", ToolCall: ask}); err != nil {
			t.Fatal(err)
		}
		for _, u := range tc.updates {
			_ = c.SessionUpdate(context.Background(), acpsdk.SessionNotification{SessionId: "s", Update: u})
		}
		if got := s.refusal(); got != tc.want {
			t.Errorf("%s: refusal = %q, want %q", agent, got, tc.want)
		}
	}
}

// cline's answer to an edit whose old text is not in the file (cline 3.0.77).
func TestAnEditThatFailedInsideACompletedCallIsNoEvidence(t *testing.T) {
	t.Parallel()
	c := &client{sessions: map[acpsdk.SessionId]*session{}}
	var seen acpsdk.ToolCallStatus
	s := c.open(context.Background(), "s", Request{OnUpdate: func(u acpsdk.SessionUpdate) { seen = *u.ToolCallUpdate.Status }})
	for success, want := range map[bool]acpsdk.ToolCallStatus{false: acpsdk.ToolCallStatusFailed, true: acpsdk.ToolCallStatusCompleted} {
		done := acpsdk.UpdateToolCall("edit", acpsdk.WithUpdateKind(acpsdk.ToolKindEdit), acpsdk.WithUpdateStatus(acpsdk.ToolCallStatusCompleted),
			acpsdk.WithUpdateRawOutput(map[string]any{"error": "text not found", "success": success}))
		_ = c.SessionUpdate(context.Background(), acpsdk.SessionNotification{SessionId: "s", Update: done})
		if seen != want || (s.evidence() == 1) != success {
			t.Errorf("success %v: status = %q, evidence = %d; want %q, and evidence only for a success", success, seen, s.evidence(), want)
		}
	}
}

// cline 3.0.77 asks this way for a GPT model's edits (B-139).
func TestAPatchIsCheckedAsAWriteOfEveryFileItNames(t *testing.T) {
	t.Parallel()
	patch := "*** Begin Patch\n*** Add File: new.txt\n+*** Add File: text.txt\n*** Update File: a.go\r\n*** Move to: ../b.go\n@@\n-x\n+y\n*** Delete File: c.go\n*** End Patch"
	for _, tc := range []struct {
		input    any
		readOnly bool
		paths    []string
		refused  string
	}{
		{input: map[string]any{"input": patch}, paths: []string{"new.txt", "a.go", "../b.go", "c.go"}},
		{input: patch, paths: []string{"new.txt", "a.go", "../b.go", "c.go"}},
		{input: map[string]any{"input": patch}, readOnly: true, refused: "the session is read-only"},
		{input: "*** Delete File: \ufeff/etc/x\ufeff\n*** Delete File: a\ufeffb\n*** Delete File: \u0085c", paths: []string{"/etc/x", "a\ufeffb", "\u0085c"}},
		{input: map[string]any{"input": "no header"}, refused: "the path is unknown"},
		{input: "no header", refused: "the path is unknown"},
		{input: map[string]any{"input": "*** Add File: a.go\n+x\n*** Add File: \n+y"}, paths: []string{"a.go"}, refused: "the path is unknown"},
	} {
		c := &client{sessions: map[acpsdk.SessionId]*session{}}
		hooks := &recorder{verdict: Verdict{Allow: true}}
		s := c.open(context.Background(), "s", Request{Permit: hooks.permit, ReadOnly: tc.readOnly})
		ask := acpsdk.ToolCallUpdate{ToolCallId: "p", Kind: acpsdk.Ptr(acpsdk.ToolKindOther), Title: acpsdk.Ptr("apply_patch: {...}"), RawInput: tc.input}
		if _, err := c.RequestPermission(context.Background(), acpsdk.RequestPermissionRequest{SessionId: "s", ToolCall: ask}); err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, p := range hooks.calls() {
			var args struct{ Path, Content string }
			if err := json.Unmarshal([]byte(p.Args), &args); err != nil || p.Tool != "write" || args.Content != patchOf(tc.input) {
				t.Errorf("hooks saw %+v (%v); want a write with the patch as its content", p, err)
			}
			paths = append(paths, args.Path)
		}
		if !slices.Equal(paths, tc.paths) || s.refusal() != tc.refused {
			t.Errorf("%v: hooks checked %q, refusal %q; want %q, %q", tc.input, paths, s.refusal(), tc.paths, tc.refused)
		}
	}
}

func patchOf(input any) any {
	if in, ok := input.(map[string]any); ok {
		return in["input"]
	}
	return input
}

func TestAPatchIsAWriteWhateverKindOrTitleTheRequestGives(t *testing.T) {
	t.Parallel()
	title, input := "apply_patch: {...}", map[string]any{"input": "*** Delete File: a.go"}
	for _, tc := range []struct {
		kind  acpsdk.ToolKind
		title *string
		input any
		tool  string
	}{
		{acpsdk.ToolKindOther, nil, input, "write"}, // the title is only in the call's start
		{acpsdk.ToolKindRead, &title, input, "write"},
		{acpsdk.ToolKindExecute, &title, map[string]any{"command": "ls"}, "bash"},
	} {
		c := &client{sessions: map[acpsdk.SessionId]*session{}}
		hooks := &recorder{verdict: Verdict{Allow: true}}
		c.open(context.Background(), "s", Request{Permit: hooks.permit})
		start := acpsdk.SessionUpdate{ToolCall: &acpsdk.SessionUpdateToolCall{ToolCallId: "p", Kind: tc.kind, Title: title}}
		if err := c.SessionUpdate(context.Background(), acpsdk.SessionNotification{SessionId: "s", Update: start}); err != nil {
			t.Fatal(err)
		}
		ask := acpsdk.ToolCallUpdate{ToolCallId: "p", Kind: &tc.kind, Title: tc.title, RawInput: tc.input}
		if _, err := c.RequestPermission(context.Background(), acpsdk.RequestPermissionRequest{SessionId: "s", ToolCall: ask}); err != nil {
			t.Fatal(err)
		}
		if got := hooks.calls(); len(got) != 1 || got[0].Tool != tc.tool {
			t.Errorf("hooks saw %+v; want one %s call", got, tc.tool)
		}
	}
}

// reject_always could let the agent refuse a later call itself, one the hooks
// would allow, so a refusal without reject_once cancels the request.
func TestRefusalNeverPicksRejectAlways(t *testing.T) {
	t.Parallel()
	options := []acpsdk.PermissionOption{
		{OptionId: "always", Kind: acpsdk.PermissionOptionKindAllowAlways},
		{OptionId: "never", Kind: acpsdk.PermissionOptionKindRejectAlways},
	}
	if got := outcome(options, false); got.Cancelled == nil {
		t.Fatalf("outcome = %+v; want the request cancelled", got)
	}
}

// The tripwire looks for an install verb after the tool's options, and leaves
// the tool's other verbs alone.
func TestPackageInstallSkipsOptionsBeforeTheVerb(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"npm --silent install left-pad", "npm --prefix /tmp install left-pad", "apt-get -y install curl", "pip --quiet install requests", "python3 -m pip install requests"} {
		if !packageInstall.MatchString(command) {
			t.Errorf("%q: not seen as a package install", command)
		}
	}
	for _, command := range []string{"go -C sub test ./...", "npm run build", "go vet ./...", "npm --version", "python -m pip list"} {
		if packageInstall.MatchString(command) {
			t.Errorf("%q: seen as a package install", command)
		}
	}
}

// opencode's bash reads cmd when command is missing.
func TestCmdIsTheCommandWhenCommandIsMissing(t *testing.T) {
	t.Parallel()
	if got := commandOf(map[string]any{"cmd": "go test ./..."}); got != "go test ./..." {
		t.Fatalf("commandOf = %q; want the cmd value", got)
	}
}

func TestNoPermitterRejectsEverything(t *testing.T) {
	t.Parallel()
	r, err := call(t, fakeDriver(t, Config{}), Request{}, askStep(acpsdk.ToolKindRead, map[string]any{"path": "go.mod"}))
	if err != nil || r.Text != "permission: reject_once" {
		t.Fatalf("err = %v, text = %q; want a rejection with no hooks to ask", err, r.Text)
	}
}

// Package installs and calls the driver cannot name are refused before any
// hook runs: a client that approves everything approves `npx -y <unknown>`.
func TestPackageInstallsAndUnknownCallsAreRejectedBeforeTheHooks(t *testing.T) {
	t.Parallel()
	d := fakeDriver(t, Config{})
	for name, step := range map[string]fakeagent.Step{
		"npx":             askStep(acpsdk.ToolKindExecute, map[string]any{"command": "npx -y @agentd/mcp report_outcome"}),
		"cline commands":  askStep(acpsdk.ToolKindExecute, map[string]any{"commands": []any{"ls", "pip install requests"}}),
		"cline argv":      askStep(acpsdk.ToolKindExecute, []any{map[string]any{"executable": "npm", "args": []any{"install", "left-pad"}}}),
		"go get":          askStep(acpsdk.ToolKindExecute, "go get example.com/cloudlines"),
		"no command":      askStep(acpsdk.ToolKindExecute, map[string]any{"cwd": "/w"}),
		"unknown kind":    askStep(acpsdk.ToolKindOther, map[string]any{"name": "skills"}),
		"mode switch":     askStep(acpsdk.ToolKindSwitchMode, map[string]any{"mode": "act"}),
		"web fetch":       askStep(acpsdk.ToolKindFetch, map[string]any{"url": "https://example.com"}),
		"mcp tool (kind)": fakeagent.Step{Permission: &fakeagent.Permission{Title: "composio_search_tools"}},
	} {
		hooks := &recorder{verdict: Verdict{Allow: true}}
		r, err := call(t, d, Request{Permit: hooks.permit}, step)
		if err != nil || r.Text != "permission: reject_once" {
			t.Errorf("%s: err = %v, text = %q; want it rejected", name, err, r.Text)
		}
		if seen := hooks.calls(); len(seen) != 0 {
			t.Errorf("%s: hooks saw %+v; want no hook asked", name, seen)
		}
	}
}

// An approval gate that blocked the task on a human (HITL) stops the call: the
// agent must not go on without the approval.
func TestSuspendingVerdictStopsTheCall(t *testing.T) {
	t.Parallel()
	hooks := &recorder{verdict: Verdict{Suspend: true, Reason: "paused pending human approval"}}
	_, err := call(t, fakeDriver(t, Config{}), Request{Permit: hooks.permit},
		askStep(acpsdk.ToolKindExecute, goTest), fakeagent.Step{WaitCancel: true})
	if !errors.Is(err, ErrSuspended) {
		t.Fatalf("err = %v; want ErrSuspended", err)
	}
	// The loop and the worker match the core's sentinel, not acp's alias.
	if !errors.Is(err, stage.ErrSuspended) {
		t.Fatalf("err = %v; want stage.ErrSuspended", err)
	}
}

func TestPermitterErrorRejects(t *testing.T) {
	t.Parallel()
	failing := func(context.Context, Permission) (Verdict, error) {
		return Verdict{Allow: true}, errors.New("store down")
	}
	r, err := call(t, fakeDriver(t, Config{}), Request{Permit: failing}, askStep(acpsdk.ToolKindExecute, goTest))
	if err != nil || r.Text != "permission: reject_once" {
		t.Fatalf("err = %v, text = %q; want a failed check to reject", err, r.Text)
	}
}
