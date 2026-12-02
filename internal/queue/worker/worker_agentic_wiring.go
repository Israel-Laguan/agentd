package worker

// Harness wiring (T-082). The pieces below are harness-only: the builtin
// agentic engine's state, its construction, and the loop-result types. They
// live in this host file, which T-071 moves out of agentd; core worker files
// neither import harness packages nor hold these types on Worker.

import (
	"context"
	"log/slog"
	"time"

	"agentd/internal/capabilities"
	"agentd/internal/config"
	"agentd/internal/gateway"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/queue/safety"
	"agentd/internal/sandbox"

	agentcontext "agentd/internal/agent/context"
	wfilecontext "agentd/internal/agent/filecontext"
	agenthooks "agentd/internal/agent/hooks"
	agentruntime "agentd/internal/agent/runtime"
	wsession "agentd/internal/agent/session"
	wskills "agentd/internal/agent/skills"
	agenttools "agentd/internal/agent/tools"
	"agentd/internal/queue/worker/agentic"
)

// harnessState is the harness state the builtin agentic engine needs. It lives
// off the core Worker struct; only host files read it.
type harnessState struct {
	toolExecutor    *agenttools.ToolExecutor
	toolRetrier     *agenttools.RetryingExecutor
	capabilities    *capabilities.Registry
	docStore        *wfilecontext.DocStore
	messageEditor   *agentcontext.MessageEditor
	checkpointStore wsession.CheckpointStore
	topicGuard      *agentruntime.TopicGuard
	toolManifest    *agenttools.ToolManifest
}

// PluginMounter loads project- and session-scoped plugins into a task-local
// hook chain and capabilities registry.
type PluginMounter interface {
	MountProject(workspacePath string, chain *agenthooks.HookChain, registry *capabilities.Registry) error
	MountSession(names []string, chain *agenthooks.HookChain, registry *capabilities.Registry) error
}

// Loop types are harness; the core keeps only the callback shape. These aliases
// keep package callers compiling until T-071 moves the harness out.
type (
	LoopStatus = agentruntime.LoopStatus
	LoopMeta   = agentruntime.LoopMeta
	LoopResult = agentruntime.LoopResult
)

const (
	LoopSuccessfulCompletion = agentruntime.LoopSuccessfulCompletion
	LoopBudgetExhausted      = agentruntime.LoopBudgetExhausted
	LoopTurnLimitExceeded    = agentruntime.LoopTurnLimitExceeded
	LoopToolFailure          = agentruntime.LoopToolFailure
)

// WorkerOptions configures a Worker. Capabilities wiring is harness; only the
// builtin host reads it.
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

func (w *Worker) setupFileContext(opts WorkerOptions) {
	if !opts.FileContext.Enabled || opts.FileContextCachePath == "" {
		return
	}
	if docStore, err := wfilecontext.NewDocStore(opts.FileContextCachePath); err == nil {
		w.h().docStore = docStore
	} else {
		slog.Warn("file context cache disabled", "error", err)
	}
}

func (w *Worker) setupOptionalLoaders(opts WorkerOptions) {
	if opts.InstructionsProjectFile != "" || opts.InstructionsUserPrefsPath != "" {
		w.instructionLoader = &InstructionLoader{
			ProjectFile:         opts.InstructionsProjectFile,
			UserPreferencesPath: opts.InstructionsUserPrefsPath,
		}
	}
	if opts.SkillsProjectDir != "" || opts.SkillsGlobalDir != "" {
		w.skillLoader = &wskills.SkillLoader{
			ProjectDir: opts.SkillsProjectDir,
			GlobalDir:  opts.SkillsGlobalDir,
		}
		w.skillRouter = &wskills.SkillRouter{
			Threshold: opts.SkillsThreshold,
			TopK:      opts.SkillsTopK,
		}
	}
}

func NewWorker(
	store models.KanbanStore,
	gw gateway.AIGateway,
	sb sandbox.Executor,
	breaker *safety.CircuitBreaker,
	sink models.EventSink,
	opts WorkerOptions,
) *Worker {
	opts = normalizeOpts(opts)
	scrubber := sandbox.NewScrubber(opts.SandboxScrubPatterns)
	var budgetTracker spec.BudgetTracker
	if opts.TokenBudget > 0 {
		budgetTracker = gateway.NewBudgetTracker(opts.TokenBudget)
	}

	w := newWorkerCore(store, gw, sb, breaker, sink, scrubber, budgetTracker, opts)
	w.wireHarness(gw, sb, sink, scrubber, store, opts)
	w.batcher = NewTaskBatcher(opts.Batching, w)
	w.setupFileContext(opts)
	w.setupOptionalLoaders(opts)
	return w
}

// wireHarness constructs the harness state read only by host files (T-082).
func (w *Worker) wireHarness(
	gw gateway.AIGateway, sb sandbox.Executor, sink models.EventSink, scrubber sandbox.Scrubber, store models.KanbanStore, opts WorkerOptions,
) {
	envVars := sandbox.BuildSandboxEnv(opts.SandboxEnvAllowlist, opts.SandboxExtraEnv)
	w.h().toolExecutor = agenttools.NewToolExecutor(sb, "", envVars, opts.SandboxWallTimeout)
	w.hooks = buildWorkerHooks(opts, w.h().toolExecutor, sink, scrubber, store)
	w.h().toolRetrier = agenttools.NewRetryingExecutor(agenttools.RetryConfig{
		MaxAttempts: opts.ToolRetries.MaxAttempts,
		BaseDelay:   opts.ToolRetries.BaseDelay,
		MaxDelay:    opts.ToolRetries.MaxDelay,
	})
	w.h().capabilities = opts.Capabilities
	w.h().checkpointStore = wsession.NewMemoryCheckpointStore()
	w.h().messageEditor = agentcontext.NewMessageEditor(w.h().checkpointStore, w.auditLogger, nil)
	w.h().topicGuard = agentruntime.NewTopicGuard(gw, opts.TopicGuard)
	w.h().toolManifest = agenttools.NewToolManifest(opts.ToolManifest)
}

// processAgentic runs the builtin agentic engine for one task attempt.
func (w *Worker) processAgentic(ctx context.Context, task models.Task, project models.Project, profile models.AgentProfile) (LoopResult, bool) {
	engine := agentic.NewEngine(agentic.Config{
		Store: w.store, Gateway: w.gateway, Sandbox: w.sandbox,
		SandboxEnvAllowlist: w.sandboxEnvAllowlist,
		SandboxExtraEnv:     w.sandboxExtraEnv,
		SandboxWallTimeout:  w.sandboxWallTimeout,
		FileContextCfg:      w.fileContextCfg, DocStore: w.h().docStore,
		ContextCfg: w.contextCfg, ContextTruncation: w.contextTruncation,
		MaxToolIterations:       w.maxToolIterations,
		BudgetTracker:           w.budgetTracker,
		ContextWarningThreshold: w.contextWarningThreshold,
		ToolFailureStreak:       w.toolFailureStreak, TruncatorMax: w.truncatorMax,
		CharacterBudget: w.characterBudget, PlanningCfg: w.planningCfg,
		MessageEditor: w.h().messageEditor, CheckpointStore: w.h().checkpointStore,
		Capabilities: w.h().capabilities, TopicGuard: w.h().topicGuard,
		CriteriaMet: w.UpdateCriteriaMet,
	}, w)
	w.attempts.begin(task.ID)
	audit := w.beginTaskAudit(task, project, profile.Provider)
	result, ok := w.runAgenticAttempt(ctx, engine, task, project, profile)
	succeeded := ok && result.IsTerminalSuccess()
	audit.failed = !succeeded
	audit.reviewHandoff = succeeded && profile.RequireReview
	w.finishTaskAudit(task, project, profile.Provider, audit)
	w.attempts.finish(task.ID, succeeded)
	if succeeded {
		w.clearAttemptHandoff(ctx, task)
	}
	return result, ok
}

// newWorkerCore constructs the core (non-harness) Worker fields.
func newWorkerCore(
	store models.KanbanStore, gw gateway.AIGateway, sb sandbox.Executor, breaker *safety.CircuitBreaker, sink models.EventSink,
	scrubber sandbox.Scrubber, budgetTracker spec.BudgetTracker, opts WorkerOptions,
) *Worker {
	return &Worker{
		store: store, gateway: gw, sandbox: sb, breaker: breaker, sink: sink,
		maxTasksPerPhase: opts.MaxTasksPerPhase,
		projectsDir:      opts.ProjectsDir,
		providerBreakers: opts.ProviderBreakers,
		canceller:        opts.Canceller, tuner: opts.Tuner, retriever: opts.Retriever,
		heartbeatInterval:   opts.HeartbeatInterval,
		sandboxWallTimeout:  opts.SandboxWallTimeout,
		sandboxEnvAllowlist: append([]string(nil), opts.SandboxEnvAllowlist...),
		sandboxExtraEnv:     append([]string(nil), opts.SandboxExtraEnv...),
		sandboxScrubber:     scrubber,
		maxRetries:          opts.MaxRetries,
		goldenCycleCap:      opts.GoldenCycleCap, goldenStallCap: opts.GoldenStallCap,
		maxToolIterations:       opts.MaxToolIterations,
		truncatorMax:            opts.AgenticTruncatorMax,
		characterBudget:         opts.AgenticCharacterBudget,
		toolTimeouts:            opts.ToolTimeouts,
		toolRetries:             opts.ToolRetries,
		tokenBudget:             opts.TokenBudget,
		budgetTracker:           budgetTracker,
		pluginMounter:           opts.PluginMounter,
		contextCfg:              opts.AgenticContext,
		contextTruncation:       opts.ContextTruncation,
		legacyHandoffTimeout:    opts.LegacyHandoffTimeout,
		externalTools:           agenthooks.ExternalToolsSet(opts.ExternalTools),
		auditLogger:             newAuditLogger(opts.Audit),
		approvalGates:           opts.ApprovalGates,
		contextWarningThreshold: opts.ContextWarningThreshold,
		toolFailureStreak:       opts.ToolFailureStreak,
		tokenUsageHook:          opts.TokenUsageHook,
		tokenStore:              opts.TokenStore,
		disableTokenRecording:   opts.DisableTokenRecording,
		fileContextCfg:          opts.FileContext,
		planningCfg:             opts.Planning,
		tieredCfg:               opts.Tiered,
		harness:                 &harnessState{},
		routes:                  opts.Routes,
		acp:                     opts.ACP,
		healingEnabled:          !opts.HealingDisabled,
		maxHealingTasks:         opts.MaxHealingTasks,
		splitMaxDepth:           opts.Split.MaxDepth,
		splitMaxSubtasks:        opts.Split.MaxSubtasks,
	}
}

// h returns the harness state, initializing it for workers built without the
// constructor.
func (w *Worker) h() *harnessState {
	if w.harness == nil {
		w.harness = &harnessState{}
	}
	return w.harness
}
