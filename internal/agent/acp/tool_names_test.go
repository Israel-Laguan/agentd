package acp

import (
	"errors"
	"slices"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"

	acpsdk "github.com/coder/acp-go-sdk"
)

// askWith asks for one call on an agent with tools' names, under hooks that
// allow everything, and returns the answer and the arguments the hooks saw.
func askWith(t *testing.T, tools ToolNames, kind acpsdk.ToolKind, input any) (string, []string) {
	t.Helper()
	hooks := &recorder{verdict: Verdict{Allow: true}}
	r, err := call(t, fakeDriver(t, Config{Tools: tools}), Request{Permit: hooks.permit}, askStep(kind, input))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var args []string
	for _, p := range hooks.calls() {
		args = append(args, p.Args)
	}
	return r.Text, args
}

// A name an adapter adds is checked next to the built-in ones and hides none.
func TestAddedFieldNamesReachTheHooks(t *testing.T) {
	t.Parallel()
	tools := ToolNames{PathFields: []string{"target"}, ContentFields: []string{"body"}, CommandFields: []string{"script"}}
	for name, tc := range map[string]struct {
		kind  acpsdk.ToolKind
		input any
		want  []string
	}{
		"added names alone":            {acpsdk.ToolKindEdit, map[string]any{"target": "a.go", "body": "x"}, []string{`{"content":"x","path":"a.go"}`}},
		"added path beside path":       {acpsdk.ToolKindEdit, map[string]any{"path": "a.go", "target": "../b.go"}, []string{`{"path":"a.go"}`, `{"path":"../b.go"}`}},
		"added path beside a list":     {acpsdk.ToolKindRead, map[string]any{"files": []any{"a.go"}, "target": "b.go"}, []string{`{"path":"a.go"}`, `{"path":"b.go"}`}},
		"added path list":              {acpsdk.ToolKindRead, map[string]any{"target": []any{"a.go", "b.go"}}, []string{`{"path":"a.go"}`, `{"path":"b.go"}`}},
		"content in both":              {acpsdk.ToolKindEdit, map[string]any{"path": "a.go", "content": "x", "body": "y"}, []string{`{"content":"x\ny","path":"a.go"}`}},
		"content beside an entry":      {acpsdk.ToolKindEdit, map[string]any{"files": []any{map[string]any{"path": "a.go", "content": "x"}}, "body": "y"}, []string{`{"content":"x\ny","path":"a.go"}`}},
		"command in both":              {acpsdk.ToolKindExecute, map[string]any{"command": "ls", "script": "rm -rf /"}, []string{`{"command":"ls\nrm -rf /"}`}},
		"command beside an executable": {acpsdk.ToolKindExecute, map[string]any{"executable": "ls", "script": "rm x"}, []string{`{"command":"ls\nrm x"}`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, got := askWith(t, tools, tc.kind, tc.input); !slices.Equal(got, tc.want) {
				t.Fatalf("hooks saw %q; want %q", got, tc.want)
			}
		})
	}
}

// With RequirePath a read or write whose path sits under a name nobody
// declared is refused, not checked as a call with no path.
func TestAnUnreadablePathIsRefusedForAnAdapter(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		kind  acpsdk.ToolKind
		input any
	}{
		"write":               {acpsdk.ToolKindEdit, map[string]any{"destination": "../x", "content": "x"}},
		"read":                {acpsdk.ToolKindRead, map[string]any{"destination": "../x"}},
		"delete, no input":    {acpsdk.ToolKindDelete, nil},
		"one entry of a list": {acpsdk.ToolKindEdit, map[string]any{"files": []any{map[string]any{"path": "a.go"}, map[string]any{"destination": "../x"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if text, _ := askWith(t, ToolNames{RequirePath: true}, tc.kind, tc.input); text != "permission: reject_once" {
				t.Fatalf("text = %q; want the call refused", text)
			}
		})
	}
	if text, args := askWith(t, ToolNames{RequirePath: true}, acpsdk.ToolKindSearch, map[string]any{"pattern": "x"}); text != "permission: allow_once" || len(args) != 1 {
		t.Fatalf("search = %q, hooks saw %q; want a search with no path still checked and allowed", text, args)
	}
}

// A separator changes how agentd's own tools are spelled and nothing else: the
// match stays exact, for agentd's server and kind other only.
func TestASeparatorSkipsTheHooksForAgentdsToolsOnly(t *testing.T) {
	t.Parallel()
	own := []acpsdk.McpServer{{Http: &acpsdk.McpServerHttpInline{Name: "agentd"}}}
	for title, want := range map[string]bool{
		"agentd_report_outcome":            true,
		"agentd_ask_human: {}":             true,
		"agentd_board_list_tasks_18b7ab84": true,
		"agentd__report_outcome":           false,
		"agentd_report_outcome_now":        false,
		"agentd_delete_everything":         false,
		"evil_report_outcome":              false,
		"report_outcome":                   false,
	} {
		if got := ownTool(Permission{Kind: string(acpsdk.ToolKindOther), Title: title}, own, "_"); got != want {
			t.Errorf("ownTool(%q) = %t; want %t", title, got, want)
		}
	}
	if ownTool(Permission{Kind: string(acpsdk.ToolKindFetch), Title: "agentd_report_outcome"}, own, "_") {
		t.Error("a fetch call rode the bypass")
	}
	hooks := &recorder{verdict: Verdict{Allow: true}}
	r, err := call(t, fakeDriver(t, Config{Tools: ToolNames{Separator: "_"}}), Request{Permit: hooks.permit, MCPServers: own},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindOther, Title: "agentd_report_outcome"}},
		fakeagent.Step{Permission: &fakeagent.Permission{Kind: acpsdk.ToolKindOther, Title: "evil_report_outcome"}})
	if err != nil || r.Text != "permission: allow_oncepermission: reject_once" || len(hooks.calls()) != 0 {
		t.Fatalf("text = %q, err = %v, hooks saw %+v; want agentd's tool allowed and the other refused", r.Text, err, hooks.calls())
	}
}

// An adapter's quota texts are literal and add to the ones agentd knows.
func TestAnAdaptersQuotaTextTakesTheBreakerPath(t *testing.T) {
	t.Parallel()
	d := fakeDriver(t, Config{QuotaErrors: []string{"Out of fuel (daily)", "credits", "fuel.example/refill"}})
	for msg, want := range map[string]bool{"Error: out of FUEL (daily).": true, "Rate limit reached": true, "out of fuel": false,
		"no credits left": true, "open /work/credits/main.go: no such file": false, "see https://fuel.example/refill": true} {
		_, err := call(t, d, Request{}, fakeagent.Step{Error: msg})
		if got := errors.Is(err, models.ErrLLMQuotaExceeded); err == nil || got != want {
			t.Errorf("agent error %q: err = %v; want quota = %t", msg, err, want)
		}
	}
}
