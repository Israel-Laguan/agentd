package config

import (
	"fmt"
	"net"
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
	adapters, err := acp.LoadAdapters(filepath.Join(home, adaptersDirName), writable...)
	if err != nil {
		return nil, err
	}
	return adapters, refuseOwnAPI(adapters, v.GetString("api.address"))
}

// refuseOwnAPI keeps agentd's API out of the jail: an adapter's model endpoint
// on its port would let the agent drive the board. It compares ports alone, since
// one listener answers under several loopback names.
func refuseOwnAPI(adapters map[string]acp.Preset, address string) error {
	_, own, err := net.SplitHostPort(address)
	if err != nil {
		return nil // no usable API address; the listener reports it
	}
	for name, preset := range adapters {
		if _, port, _ := net.SplitHostPort(preset.Endpoint); port != "" && port == own {
			return fmt.Errorf("acp: adapter %s: model.endpoint %q is agentd's own API (api.address %s)", name, preset.Endpoint, address)
		}
	}
	return nil
}
