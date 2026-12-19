package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/viper"

	"agentd/internal/sandbox"
)

const (
	defaultSandboxBackend           = "auto"
	defaultSandboxInactivityTimeout = 60 * time.Second
	defaultSandboxWallTimeout       = 10 * time.Minute
	defaultSandboxKillGrace         = 2 * time.Second
	defaultSandboxMaxLogBytes       = 5 * 1024 * 1024
	defaultSandboxAddressSpaceBytes = 2 * 1024 * 1024 * 1024
	defaultSandboxCPULimitSeconds   = 600
	defaultSandboxOpenFilesLimit    = 1024
	defaultSandboxProcessesLimit    = 256
	defaultAgentAddressSpaceBytes   = 4 * 1024 * 1024 * 1024
	defaultAgentCPULimitSeconds     = 600
)

var defaultSandboxEnvAllowlist = []string{"PATH", "HOME", "LANG", "LC_ALL", "USER"}
var defaultSandboxExtraEnv = []string{"CI=true", "DEBIAN_FRONTEND=noninteractive", "NO_COLOR=1"}

type SandboxLimitsConfig struct {
	AddressSpaceBytes uint64
	CPUSeconds        uint64
	OpenFiles         uint64
	Processes         uint64
}

type SandboxConfig struct {
	Backend           string
	InactivityTimeout time.Duration
	WallTimeout       time.Duration
	KillGrace         time.Duration
	MaxLogBytes       int
	EnvAllowlist      []string
	ExtraEnv          []string
	ScrubPatterns     []string
	// ToolchainPaths are host directories bound read-only into the jail, with
	// their bin directories on its PATH (B-081).
	ToolchainPaths []string
	Limits         SandboxLimitsConfig
	// AgentLimits bound an ACP agent's process (T-081); only the address
	// space and CPU time are used.
	AgentLimits SandboxLimitsConfig
}

func setSandboxDefaults(v *viper.Viper) {
	v.SetDefault("sandbox.backend", defaultSandboxBackend)
	v.SetDefault("sandbox.inactivity_timeout", defaultSandboxInactivityTimeout.String())
	v.SetDefault("sandbox.wall_timeout", defaultSandboxWallTimeout.String())
	v.SetDefault("sandbox.kill_grace", defaultSandboxKillGrace.String())
	v.SetDefault("sandbox.max_log_bytes", defaultSandboxMaxLogBytes)
	v.SetDefault("sandbox.env_allowlist", defaultSandboxEnvAllowlist)
	v.SetDefault("sandbox.extra_env", defaultSandboxExtraEnv)
	v.SetDefault("sandbox.scrub_patterns", []string{})
	v.SetDefault("sandbox.toolchain_paths", []string{})
	v.SetDefault("sandbox.limits.address_space_bytes", defaultSandboxAddressSpaceBytes)
	v.SetDefault("sandbox.limits.cpu_seconds", defaultSandboxCPULimitSeconds)
	v.SetDefault("sandbox.limits.open_files", defaultSandboxOpenFilesLimit)
	v.SetDefault("sandbox.limits.processes", defaultSandboxProcessesLimit)
	v.SetDefault("sandbox.agent_limits.address_space_bytes", defaultAgentAddressSpaceBytes)
	v.SetDefault("sandbox.agent_limits.cpu_seconds", defaultAgentCPULimitSeconds)
}

func loadSandboxConfig(v *viper.Viper) SandboxConfig {
	cfg := SandboxConfig{
		Backend:           v.GetString("sandbox.backend"),
		InactivityTimeout: v.GetDuration("sandbox.inactivity_timeout"),
		WallTimeout:       v.GetDuration("sandbox.wall_timeout"),
		KillGrace:         v.GetDuration("sandbox.kill_grace"),
		MaxLogBytes:       v.GetInt("sandbox.max_log_bytes"),
		EnvAllowlist:      v.GetStringSlice("sandbox.env_allowlist"),
		ExtraEnv:          v.GetStringSlice("sandbox.extra_env"),
		ScrubPatterns:     v.GetStringSlice("sandbox.scrub_patterns"),
		ToolchainPaths:    v.GetStringSlice("sandbox.toolchain_paths"),
		Limits: SandboxLimitsConfig{
			AddressSpaceBytes: v.GetUint64("sandbox.limits.address_space_bytes"),
			CPUSeconds:        v.GetUint64("sandbox.limits.cpu_seconds"),
			OpenFiles:         v.GetUint64("sandbox.limits.open_files"),
			Processes:         v.GetUint64("sandbox.limits.processes"),
		},
		AgentLimits: SandboxLimitsConfig{
			AddressSpaceBytes: v.GetUint64("sandbox.agent_limits.address_space_bytes"),
			CPUSeconds:        v.GetUint64("sandbox.agent_limits.cpu_seconds"),
		},
	}
	if cfg.Backend == "" {
		cfg.Backend = defaultSandboxBackend
	}
	if cfg.InactivityTimeout <= 0 {
		cfg.InactivityTimeout = defaultSandboxInactivityTimeout
	}
	if cfg.WallTimeout <= 0 {
		cfg.WallTimeout = defaultSandboxWallTimeout
	}
	if cfg.KillGrace <= 0 {
		cfg.KillGrace = defaultSandboxKillGrace
	}
	if cfg.MaxLogBytes <= 0 {
		cfg.MaxLogBytes = defaultSandboxMaxLogBytes
	}
	if len(cfg.EnvAllowlist) == 0 {
		cfg.EnvAllowlist = append([]string(nil), defaultSandboxEnvAllowlist...)
	}
	if len(cfg.ExtraEnv) == 0 {
		cfg.ExtraEnv = append([]string(nil), defaultSandboxExtraEnv...)
	}
	if cfg.Limits.AddressSpaceBytes == 0 {
		cfg.Limits.AddressSpaceBytes = defaultSandboxAddressSpaceBytes
	}
	if cfg.Limits.CPUSeconds == 0 {
		cfg.Limits.CPUSeconds = defaultSandboxCPULimitSeconds
	}
	if cfg.Limits.OpenFiles == 0 {
		cfg.Limits.OpenFiles = defaultSandboxOpenFilesLimit
	}
	if cfg.Limits.Processes == 0 {
		cfg.Limits.Processes = defaultSandboxProcessesLimit
	}
	cfg.AgentLimits = agentLimitsOrDefault(cfg.AgentLimits)
	return cfg
}

// agentLimitsOrDefault fills an ACP agent's unset limits (T-081).
func agentLimitsOrDefault(limits SandboxLimitsConfig) SandboxLimitsConfig {
	if limits.AddressSpaceBytes == 0 {
		limits.AddressSpaceBytes = defaultAgentAddressSpaceBytes
	}
	if limits.CPUSeconds == 0 {
		limits.CPUSeconds = defaultAgentCPULimitSeconds
	}
	return limits
}

// validateSandboxConfig rejects settings the sandbox would otherwise accept
// and quietly weaken: an unknown backend became auto and a pattern that does
// not compile was dropped from the scrubber.
func validateSandboxConfig(cfg SandboxConfig) error {
	if err := sandbox.ValidateBackend(cfg.Backend); err != nil {
		return fmt.Errorf("sandbox.backend: %w", err)
	}
	if err := sandbox.ValidateScrubPatterns(cfg.ScrubPatterns); err != nil {
		return fmt.Errorf("sandbox.scrub_patterns: %w", err)
	}
	if err := validateToolchainPaths(cfg.ToolchainPaths); err != nil {
		return fmt.Errorf("sandbox.toolchain_paths: %w", err)
	}
	return nil
}

// validateToolchainPaths requires each toolchain path to be an existing,
// absolute, clean directory other than / (also after resolving symlinks):
// bwrap would otherwise fail every command on a missing bind, and / would
// expose the whole host.
func validateToolchainPaths(paths []string) error {
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
			return fmt.Errorf("%q must be an absolute, clean path other than /", path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("%q: %w", path, err)
		}
		if resolved == "/" {
			return fmt.Errorf("%q resolves to /", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("%q: %w", path, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%q is not a directory", path)
		}
	}
	return nil
}
