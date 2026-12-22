package acp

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
