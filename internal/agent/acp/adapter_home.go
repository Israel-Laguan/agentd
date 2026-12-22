package acp

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var placeholder = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// home writes the run's home and returns the argv run in the jail. The jail
// clears the environment, so env sets the agent's variables.
func (f adapterFile) home(name string, l Launch) ([]string, error) {
	if f.MCPFromHome && l.MCPURL == "" {
		return nil, fmt.Errorf("acp: %s needs agentd's MCP url for its settings file", name)
	}
	if f.Model.Provider != "" {
		if err := checkModel(name, f.Model.Provider, l.Model); err != nil {
			return nil, err
		}
	}
	login, err := f.writeLogin(l)
	if err != nil {
		return nil, err
	}
	for _, rel := range f.Seed {
		if err := seed(l.UserHome, l.Home, rel); err != nil {
			return nil, fmt.Errorf("acp: seed %s %s: %w", name, rel, err)
		}
	}
	values := map[string]string{"{{home}}": l.Home, "{{model}}": l.Model, "{{mcp_url}}": l.MCPURL, "{{model_url}}": l.ModelURL, "{{login}}": login}
	for _, w := range f.Files {
		if w.Text != nil {
			err = writeHomeFile(l.Home, w.Path, []byte(fill(*w.Text, values).(string)))
		} else {
			err = writeHomeJSON(l.Home, w.Path, fill(w.JSON, values))
		}
		if err != nil {
			return nil, err
		}
	}
	return f.argv(l.Executable, values)
}

func (f adapterFile) argv(executable string, values map[string]string) ([]string, error) {
	var argv []string
	if len(f.Env) > 0 {
		argv = append(argv, "env")
	}
	for _, key := range slices.Sorted(maps.Keys(f.Env)) {
		value := fill(f.Env[key], values)
		text, ok := value.(string)
		if !ok {
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			text = string(raw)
		}
		argv = append(argv, key+"="+text)
	}
	argv = append(argv, executable)
	for _, arg := range f.Args {
		argv = append(argv, fill(arg, values).(string))
	}
	return argv, nil
}

// writeLogin copies the declared entries of the user's login into the run's
// home and returns the selected one, the last declared that exists. Under a
// field, the file's other fields stay as written: cline drops a file that
// fails its schema and then sees no login. The copy is dropped with the run
// and never written back (B-105).
func (f adapterFile) writeLogin(l Launch) (string, error) {
	if f.Login == nil {
		return "", nil
	}
	var file map[string]json.RawMessage
	if err := readLogin(l.Credentials, &file); err != nil {
		return "", err
	}
	entries := file
	if f.Login.Under != "" {
		entries = nil
		_ = json.Unmarshal(file[f.Login.Under], &entries) // a missing or odd field leaves no login
	}
	keep, selected := map[string]json.RawMessage{}, ""
	for _, entry := range f.Login.Entries {
		if login, ok := entries[entry]; ok {
			keep[entry], selected = login, entry
		}
	}
	if selected == "" {
		return "", fmt.Errorf("acp: %s has no login for provider %q", l.Credentials, strings.Join(f.Login.Entries, `" or "`))
	}
	if f.Login.Under == "" {
		return selected, writeHomeJSON(l.Home, f.Login.File, keep)
	}
	var err error
	if file[f.Login.Under], err = json.Marshal(keep); err != nil {
		return "", err
	}
	if f.Login.SelectedField != "" {
		if file[f.Login.SelectedField], err = json.Marshal(selected); err != nil {
			return "", err
		}
	}
	return selected, writeHomeJSON(l.Home, f.Login.File, file)
}

// fill replaces the placeholders in every string of a JSON tree. It works on
// the decoded tree, so a value cannot end a string or add a field, and in one
// pass, so a value that holds a placeholder stays as it is.
func fill(v any, values map[string]string) any {
	switch v := v.(type) {
	case string:
		return placeholder.ReplaceAllStringFunc(v, func(name string) string { return values[name] })
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = fill(item, values)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = fill(item, values)
		}
		return out
	}
	return v
}

// siblingBinary is name next to the real file found resolves to: a wrapper on
// PATH is usually a link into its package.
func siblingBinary(found, name string) (string, error) {
	wrapper, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", err
	}
	binary := filepath.Join(filepath.Dir(wrapper), name)
	if _, err := os.Stat(binary); err != nil {
		return "", fmt.Errorf("acp: no %s next to %s: %w", name, wrapper, err)
	}
	return binary, nil
}
