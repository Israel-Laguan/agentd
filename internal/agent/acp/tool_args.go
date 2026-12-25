package acp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	acpsdk "github.com/coder/acp-go-sdk"
)

// newPermissions is call as the hooks check it: one Permission per file a
// read or write names (cline's read_files takes several), any other call as
// one. A search with no path reads the workspace; any other call with no
// path is one Permission without it.
func newPermissions(call acpsdk.ToolCallUpdate, names ToolNames) []Permission {
	p := newPermission(call, names)
	if p.Tool != "read" && p.Tool != "write" {
		return []Permission{p}
	}
	files := names.filesOf(call.RawInput)
	patch := isPatch(call.Title)
	if patch {
		files = patchFiles(call.RawInput)
	}
	switch {
	case len(files) > 0:
	case p.Kind == string(acpsdk.ToolKindSearch):
		files = []fileRef{{path: "."}} // a search that names no path searches the workspace
	default:
		files = []fileRef{{}}
	}
	in, _ := call.RawInput.(map[string]any)
	perms := make([]Permission, len(files))
	for i, f := range files {
		perms[i] = p
		perms[i].Args = names.fileArgs(p.Tool, f.path, f.entry, in)
		perms[i].unknownPath = (names.RequirePath || patch) && f.path == ""
	}
	return perms
}

// fileArgs is one file of a read or write in agentd's shape, {path} or
// {path, content}. Agents name them their own way: opencode's edit sends
// filePath, oldString and newString. A write's content is the file's own
// entry's, then the call's, so every file of a batched write is checked
// with what it would get.
func (n ToolNames) fileArgs(tool, path string, entry, in map[string]any) string {
	args := map[string]string{}
	if path != "" {
		args["path"] = path
	}
	if tool == "write" {
		// A write without content gets none; an alias that was absent is not
		// written as "".
		if content := n.contentOf(entry, in); len(content) > 0 {
			args["content"] = strings.Join(content, "\n")
		}
	}
	out, _ := json.Marshal(args)
	return string(out)
}

// contentOf is a write's content: the first built-in name's, from the file's
// own entry or else the call, then every added name's from both, so the hooks
// check all of it.
func (n ToolNames) contentOf(entry, in map[string]any) []string {
	var parts []string
	for _, m := range []map[string]any{entry, in} {
		if content, ok := firstContent(m); ok {
			parts = append(parts, content)
			break
		}
	}
	for _, m := range []map[string]any{entry, in} {
		for _, key := range n.ContentFields {
			if s, ok := m[key].(string); ok && !slices.Contains(parts, s) {
				parts = append(parts, s)
			}
		}
	}
	return parts
}

func firstContent(m map[string]any) (string, bool) {
	for _, key := range []string{"content", "newString", "new_string"} {
		if s, ok := m[key].(string); ok {
			return s, true
		}
	}
	return "", false
}

// fileRef is one file a call names, with the entry that named it (nil for a
// bare path string).
type fileRef struct {
	path  string
	entry map[string]any
}

// filesOf reads the files a call names: a path string, a list of them or of
// {path} entries, cline's {files}, {file_paths} or {paths}, or one entry
// whose path is path, filePath or file_path. The files under the agent's added
// names follow those. With RequirePath an item that names no file is one with
// no path, so its call is refused instead of losing the item.
func (n ToolNames) filesOf(raw any) []fileRef {
	switch v := raw.(type) {
	case string:
		return []fileRef{{path: v}}
	case []any:
		var files []fileRef
		for _, item := range v {
			files = append(files, n.readable(n.filesOf(item))...)
		}
		return files
	case map[string]any:
		files := n.builtinFiles(v)
		for _, key := range n.PathFields {
			value, ok := v[key]
			if !ok {
				continue
			}
			for _, f := range n.readable(n.filesOf(value)) {
				if f.entry == nil {
					f.entry = v
				}
				files = append(files, f)
			}
		}
		return files
	}
	return nil
}

// isPatch reports a call to cline's apply_patch, by the title cline 3.0.77
// gives it: "apply_patch: <arguments JSON>".
func isPatch(title *string) bool {
	if title == nil {
		return false
	}
	return strings.HasPrefix(*title, "apply_patch: ")
}

// patchHeader is a line of a patch that names a file. cline reads one only at
// the start of a line, and trims the path.
var patchHeader = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to):(.*)$`)

// patchFiles are the files a patch writes, each with the whole patch as its
// content, so the hooks check all of it.
func patchFiles(raw any) []fileRef {
	if in, ok := raw.(map[string]any); ok {
		raw = in["input"]
	}
	patch, _ := raw.(string)
	var files []fileRef
	for _, header := range patchHeader.FindAllStringSubmatch(patch, -1) {
		// As JavaScript's trim does: it drops U+FEFF and keeps U+0085, unlike TrimSpace.
		path := strings.TrimFunc(header[1], func(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) })
		files = append(files, fileRef{path: path, entry: map[string]any{"content": patch}})
	}
	return files
}

// Paths are the files a call's input names, for a caller that reports what a
// call touched: cline gives the path only there.
func (n ToolNames) Paths(input any) []string {
	files := patchFiles(input)
	if len(files) == 0 {
		files = n.filesOf(input)
	}
	var paths []string
	for _, f := range files {
		if f.path != "" {
			paths = append(paths, f.path)
		}
	}
	return paths
}

func (n ToolNames) builtinFiles(v map[string]any) []fileRef {
	for _, key := range []string{"files", "file_paths", "paths"} {
		if list, ok := v[key]; ok {
			return n.readable(n.filesOf(list))
		}
	}
	if path := firstString(v, "path", "filePath", "file_path"); path != "" {
		return []fileRef{{path: path, entry: v}}
	}
	return nil
}

// readable is files, or with RequirePath one file with no path when empty.
func (n ToolNames) readable(files []fileRef) []fileRef {
	if len(files) == 0 && n.RequirePath {
		return []fileRef{{}}
	}
	return files
}

func firstString(in map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := in[key].(string); ok {
			return s
		}
	}
	return ""
}

// commandOf reads the command from an execute call's raw input, in the shapes
// cline's run_commands takes: a string, a list, or an object with command or
// commands, where an item is a string or {executable, args}. opencode sends
// command, and its bash falls back to cmd. What the added fields hold follows
// on lines of its own, so the hooks check every command the call names.
func commandOf(raw any, added ...string) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		return commandLines(v, added)
	case map[string]any:
		commands := []any{builtinCommand(v, added)}
		for _, key := range added {
			commands = append(commands, v[key])
		}
		return commandLines(commands, added)
	}
	return ""
}

func commandLines(items []any, added []string) string {
	var lines []string
	for _, item := range items {
		if line := commandOf(item, added...); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func builtinCommand(v map[string]any, added []string) string {
	if exe, ok := v["executable"].(string); ok {
		words := []string{exe}
		args, _ := v["args"].([]any)
		for _, arg := range args {
			words = append(words, fmt.Sprint(arg))
		}
		return strings.TrimSpace(strings.Join(words, " "))
	}
	for _, key := range []string{"command", "cmd", "commands"} {
		if command, ok := v[key]; ok {
			return commandOf(command, added...)
		}
	}
	return ""
}
