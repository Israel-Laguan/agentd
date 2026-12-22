package acp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"agentd/internal/paths"
)

var adapterName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// LoadAdapters reads the operator's adapters, dir/<name>.yaml, by name; no
// directory means none. An adapter decides what an agent may reach, so dir is
// the operator's alone: it may not lie under writable, the directories agents
// write to, and no link in it is followed (US-011, B-063).
func LoadAdapters(dir string, writable ...string) (map[string]Preset, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("acp: adapters: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("acp: adapters: %s is a symlink or not a directory", dir)
	}
	if err := refuseWritable(dir, writable); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("acp: adapters: %w", err)
	}
	out := map[string]Preset{}
	for _, entry := range entries {
		switch filepath.Ext(entry.Name()) {
		case ".yaml":
		case ".yml":
			return nil, fmt.Errorf("acp: adapters: name %s with the .yaml ending", filepath.Join(dir, entry.Name()))
		default:
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".yaml")
		if out[name], err = loadAdapter(name, filepath.Join(dir, entry.Name()), entry); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func loadAdapter(name, path string, entry fs.DirEntry) (Preset, error) {
	if !entry.Type().IsRegular() {
		return Preset{}, fmt.Errorf("acp: adapter %s is a symlink or not a regular file", path)
	}
	if !adapterName.MatchString(name) {
		return Preset{}, fmt.Errorf("acp: adapter %s: %q is not a usable name (letters, digits, . _ -)", path, name)
	}
	if _, taken := Presets[name]; taken {
		return Preset{}, fmt.Errorf("acp: adapter %s: %q is a built-in agent; pick another name", path, name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Preset{}, fmt.Errorf("acp: adapter %s: %w", name, err)
	}
	p, err := ParseAdapter(name, data)
	p.Tools.RequirePath = true
	return p, err
}

// refuseWritable compares real paths, so a link above dir hides nothing.
func refuseWritable(dir string, writable []string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("acp: adapters: %w", err)
	}
	for _, root := range writable {
		resolved, err := filepath.EvalSymlinks(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue // dir exists, so it is not under it
		}
		if err != nil {
			return fmt.Errorf("acp: adapters: %w", err)
		}
		if paths.IsWithinRoot(resolved, real) {
			return fmt.Errorf("acp: adapters: %s is inside %s, which agents write to; move projects_dir or uploads_dir", dir, root)
		}
	}
	return nil
}

// FindPreset is the agent a config's preset names: a built-in, or one of
// adapters, which cannot reuse a built-in's name.
func FindPreset(adapters map[string]Preset, name string) (Preset, bool) {
	if p, ok := Presets[name]; ok {
		return p, true
	}
	p, ok := adapters[name]
	return p, ok
}
