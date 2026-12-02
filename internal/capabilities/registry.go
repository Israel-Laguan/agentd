// Package capabilities retains the builtin harness adapter API.
package capabilities

import "agentd/internal/capability"

// Registry and CapabilityAdapter remain aliases for the shared contract.
type Registry = capability.Registry
type CapabilityAdapter = capability.CapabilityAdapter

// NewRegistry returns an empty capability registry.
func NewRegistry() *Registry { return capability.NewRegistry() }
