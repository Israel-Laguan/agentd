package main

import (
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/config"
	"agentd/internal/gateway/route"
	"agentd/internal/sandbox"
)

// The worker finds an operator adapter only through its runtime, so the set
// the config loaded must reach it (US-011).
func TestTheACPRuntimeCarriesTheConfigsAdapters(t *testing.T) {
	cfg := config.Config{}
	cfg.Gateway.Adapters = map[string]acp.Preset{"mine": {Command: "agent"}}
	deps := runtimeDeps{sandbox: &sandbox.BashExecutor{Root: t.TempDir()}}
	if rt, err := buildACPRuntime(deps, cfg); rt != nil || err != nil {
		t.Fatalf("runtime = %v, %v; want none with no acp agent routed", rt, err)
	}
	cfg.Gateway.Routing.Agents = map[string]route.Agent{"coder": {Kind: route.KindACP, Preset: "mine"}}
	rt, err := buildACPRuntime(deps, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	if rt.Adapters["mine"].Command != "agent" {
		t.Fatalf("runtime adapters = %+v; want the config's", rt.Adapters)
	}
}
