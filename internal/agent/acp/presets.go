package acp

import (
	"embed"
	"path"
	"strings"
)

//go:embed adapters/*.yaml
var builtinAdapters embed.FS

// Presets are the agents agentd ships, each an adapter file in adapters/.
// Operators add theirs with LoadAdapters. Tests add fakes before anything
// reads the map; it is not locked.
var Presets = builtinPresets()

// builtinPresets panics on a bad file: the files are compiled in, so any test
// run finds it.
func builtinPresets() map[string]Preset {
	files, err := builtinAdapters.ReadDir("adapters")
	if err != nil {
		panic(err)
	}
	out := map[string]Preset{}
	for _, file := range files {
		data, err := builtinAdapters.ReadFile(path.Join("adapters", file.Name()))
		if err != nil {
			panic(err)
		}
		name := strings.TrimSuffix(file.Name(), ".yaml")
		if out[name], err = ParseAdapter(name, data); err != nil {
			panic(err)
		}
	}
	return out
}
