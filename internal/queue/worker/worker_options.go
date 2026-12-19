package worker

// Worker options and shared capability interfaces.

import (
	"context"
	"time"

	capabilities "agentd/internal/capability"
	"agentd/internal/config"
	"agentd/internal/gateway"
	"agentd/internal/gateway/route"
	"agentd/internal/queue/planning"
	"agentd/internal/queue/safety"

	agenthooks "agentd/internal/agent/hooks"
)

// PluginMounter loads project- and session-scoped plugins into a task-local
// hook chain and capabilities registry.
type PluginMounter interface {
	MountProject(workspacePath string, chain *agenthooks.HookChain, registry *capabilities.Registry) error
	MountSession(names []string, chain *agenthooks.HookChain, registry *capabilities.Registry) error
}

// WorkerOptions configures a Worker. Capabilities is read by the task batcher
// (core) and by the builtin host harness.
type WorkerOptions struct {
	GoldenCycleCap             int
	GoldenStallCap             int
	ProjectsDir                string
	MaxRetries                 int
	MaxToolIterations          int
	TokenBudget                int
	AgenticTruncatorMax        int
	AgenticCharacterBudget     int
	AgenticContext             config.AgenticContextConfig
	ContextTruncation          gateway.TruncationStrategy // cuts agent and subagent context over budget
	Canceller                  *CancelRegistry
	Tuner                      *planning.ParameterTuner
	Retriever                  MemoryRetriever
	HeartbeatInterval          time.Duration
	SandboxWallTimeout         time.Duration
	SandboxEnvAllowlist        []string
	SandboxExtraEnv            []string
	SandboxScrubPatterns       []string
	Capabilities               *capabilities.Registry
	Hooks                      *agenthooks.HookChain
	PluginMounter              PluginMounter
	InstructionsProjectFile    string
	InstructionsUserPrefsPath  string
	SkillsProjectDir           string
	SkillsGlobalDir            string
	SkillsThreshold            float64
	SkillsTopK                 int
	LegacyHandoffTimeout       time.Duration
	ToolTimeouts               config.ToolTimeoutsConfig
	ToolRetries                config.ToolRetriesConfig
	ExternalTools              []string
	ToolCredentials            map[string]string
	DisableCredentialDetection bool
	Audit                      config.AuditConfig
	ApprovalGates              config.ApprovalGatesConfig
	ContextWarningThreshold    float64
	ToolFailureStreak          int
	TokenUsageHook             func(int)
	// TokenStore, when set, persists per-call token usage to the task row in the
	// database on every LLM call, independently of TokenUsageHook.
	TokenStore TokenUsageStore
	// DisableTokenRecording, when true, makes RecordTaskTokenUsage skip the TokenStore
	// calls. Intended for tests that use real stores but minimal schemas or that
	// want to avoid token side effects.
	DisableTokenRecording bool
	FileContext           config.FileContextConfig
	FileContextCachePath  string
	Planning              config.AgenticPlanningConfig
	// MaxTasksPerPhase caps the tasks in one next-phase plan (gateway.max_tasks_per_phase).
	MaxTasksPerPhase int
	Tiered           config.TieredConfig
	TopicGuard       config.TopicGuardConfig
	ToolManifest     config.ToolManifestConfig
	Batching         config.BatchingConfig
	ProviderBreakers *safety.ProviderBreakers
	HealingDisabled  bool
	MaxHealingTasks  int
	Split            config.SplitConfig
	// Routes is the agents: and stages: table. The worker resolves it where it
	// picks a stage agent, so a route can name an acp agent.
	Routes route.Table
	// ACP runs the stages routed to acp agents; nil when no agent is kind acp.
	ACP *ACPRuntime
	// ProviderProbe makes one cheap provider request. An ACP completion on a
	// HALF_OPEN breaker runs it, since the completion itself proves nothing
	// about the provider; nil leaves the breaker as it is.
	ProviderProbe func(context.Context) error
}

func normalizeOpts(opts WorkerOptions) WorkerOptions {
	if opts.GoldenCycleCap <= 0 {
		opts.GoldenCycleCap = config.DefaultGoldenCycleCap
	}
	if opts.GoldenStallCap <= 0 {
		opts.GoldenStallCap = config.DefaultGoldenStallCap
	}
	if opts.MaxRetries < 1 {
		opts.MaxRetries = DefaultMaxRetries
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 30 * time.Second
	}
	if opts.SandboxWallTimeout <= 0 {
		opts.SandboxWallTimeout = 10 * time.Minute
	}
	if len(opts.SandboxEnvAllowlist) == 0 {
		opts.SandboxEnvAllowlist = []string{"PATH", "HOME", "LANG", "LC_ALL", "USER"}
	}
	if len(opts.SandboxExtraEnv) == 0 {
		opts.SandboxExtraEnv = []string{"CI=true", "DEBIAN_FRONTEND=noninteractive", "NO_COLOR=1"}
	}
	if opts.MaxToolIterations <= 0 {
		opts.MaxToolIterations = config.DefaultMaxToolIterations
	}
	if opts.AgenticTruncatorMax <= 0 {
		opts.AgenticTruncatorMax = config.DefaultAgenticTruncatorMax
	}
	if opts.AgenticCharacterBudget < 0 {
		opts.AgenticCharacterBudget = config.DefaultAgenticCharacterBudget
	}
	if opts.LegacyHandoffTimeout <= 0 {
		opts.LegacyHandoffTimeout = config.DefaultLegacyHandoffTimeout
	}
	if opts.Batching.MaxBatchSize < 1 {
		opts.Batching.MaxBatchSize = config.DefaultBatchingMaxBatchSize
	}
	if opts.Batching.MaxBatchSize > config.MaxBatchingMaxBatchSize {
		opts.Batching.MaxBatchSize = config.MaxBatchingMaxBatchSize
	}
	return opts
}
