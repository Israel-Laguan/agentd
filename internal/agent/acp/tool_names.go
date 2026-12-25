package acp

import (
	"cmp"
	"regexp"

	acpsdk "github.com/coder/acp-go-sdk"
)

// ToolNames is how one agent names what the permission check reads (US-011).
// Every field adds to the names agentd already knows and never replaces one,
// so a wrong entry can make a call harder to allow, not easier.
type ToolNames struct {
	// Separator joins server and tool in the title of an MCP call; empty is "__".
	Separator string
	// PathFields, ContentFields and CommandFields are further input fields
	// that hold a file path, a write's content and a shell command.
	PathFields, ContentFields, CommandFields []string
	// RequirePath refuses a file read or write whose path agentd cannot read:
	// the hooks would check it as a call with no path. Set for every operator
	// adapter, whose field names nobody measured.
	RequirePath bool
}

// namedTool is a title that names a tool, alone or before its arguments, as
// cline titles an MCP call ("server__tool: <arguments JSON>"). Any other title
// is free text.
var namedTool = regexp.MustCompile(`^([\w.-]{1,100})(?:: |$)`)

// ToolName is the tool a call ran, for a caller that reports calls: agentd's
// name for a kind the hooks check, the name in an MCP call's title, or the ACP
// kind. A search is not a read here, or a searched folder counts as a file read twice.
func ToolName(kind acpsdk.ToolKind, title string) string {
	if kind == acpsdk.ToolKindSearch {
		return "search"
	}
	if tool := toolForKind[kind]; tool != "" {
		return tool
	}
	kind = cmp.Or(kind, acpsdk.ToolKindOther)
	if name := namedTool.FindStringSubmatch(title); kind == acpsdk.ToolKindOther && name != nil {
		return name[1]
	}
	return string(kind)
}
