package config

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/viper"

	"agentd/internal/agent/acp"
)

const adaptersDirName = "adapters"

// loadAdapters reads <home>/adapters (US-011). The directories the API and
// agents write to are refused as its place.
func loadAdapters(v *viper.Viper) (map[string]acp.Preset, error) {
	home := v.GetString("home")
	if home == "" {
		return nil, nil
	}
	var writable []string
	for _, key := range []string{"projects_dir", "uploads_dir"} {
		if v.GetString(key) == "" {
			continue
		}
		dir, err := normalizeConfiguredPath(v.GetString(key))
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", key, err)
		}
		writable = append(writable, dir)
	}
	return acp.LoadAdapters(filepath.Join(home, adaptersDirName), writable...)
}
