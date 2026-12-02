package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"

	"agentd/internal/config"
	"agentd/internal/gateway"
	"agentd/internal/gateway/route"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/queue/runaudit"
	"agentd/internal/queue/safety"
	"agentd/internal/sandbox"
	"agentd/internal/stage"

	agenthooks "agentd/internal/agent/hooks"
	wskills "agentd/internal/agent/skills"
)

const DefaultMaxRetries = 3

type Worker struct {
	attempts attemptRecords
	store    models.KanbanStore
	gateway  gateway.AIGateway
	// stageAgent runs the task-creation stages (healing split, elicitor, work
	// plan, next-phase plan). It defaults to a ModelAgent over gateway.
	stageAgent stage.Agent
	// routes picks the stage agent: a purpose routed to an acp agent runs on
	// acp, through the ACP runtime, instead of the model agent or builtin loop.
	routes route.Table
	acp    *ACPRuntime
	// maxTasksPerPhase caps the tasks in one next-phase plan.
	maxTasksPerPhase        int
	sandbox                 sandbox.Executor
	breaker                 *safety.CircuitBreaker
	providerBreakers        *safety.ProviderBreakers
	sink                    models.EventSink
	projectsDir             string
	canceller               *CancelRegistry
	tuner                   *planning.ParameterTuner
	retriever               MemoryRetriever
	heartbeatInterval       time.Duration
	sandboxWallTimeout      time.Duration
	sandboxEnvAllowlist     []string
	sandboxExtraEnv         []string
	sandboxScrubber         sandbox.Scrubber
	maxRetries              int
	goldenCycleCap          int
	goldenStallCap          int
	maxToolIterations       int
	truncatorMax            int
	characterBudget         int
	toolTimeouts            config.ToolTimeoutsConfig
	toolRetries             config.ToolRetriesConfig
	tokenBudget             int
	budgetTracker           spec.BudgetTracker
	hooks                   *agenthooks.HookChain
	pluginMounter           PluginMounter
	contextCfg              config.AgenticContextConfig
	contextTruncation       gateway.TruncationStrategy
	instructionLoader       *InstructionLoader
	skillLoader             *wskills.SkillLoader
	skillRouter             *wskills.SkillRouter
	legacyHandoffTimeout    time.Duration
	externalTools           map[string]struct{}
	auditLogger             *runaudit.AuditLogger
	approvalGates           config.ApprovalGatesConfig
	contextWarningThreshold float64
	toolFailureStreak       int
	tokenUsageHook          func(int)
	tokenStore              TokenUsageStore
	disableTokenRecording   bool
	fileContextCfg          config.FileContextConfig
	needsContextInterceptor func(context.Context, models.Task, string) bool
	planningCfg             config.AgenticPlanningConfig
	tieredCfg               config.TieredConfig
	batcher                 *TaskBatcher
	healingEnabled          bool
	maxHealingTasks         int
	splitMaxDepth           int
	splitMaxSubtasks        int
}

type MemoryRetriever interface {
	Recall(ctx context.Context, intent, projectID, userID string) []models.Memory
}

type TokenUsageStore interface {
	AddTokenUsage(ctx context.Context, taskID string, tokens int) error
	AddUsageDetails(ctx context.Context, taskID string, details spec.UsageDetails) error
}

var errNoTaskCreationAgent = errors.New("worker: no task-creation agent or gateway configured")

type unavailableAgent struct{}

func (unavailableAgent) Call(ctx context.Context, _ stage.StageRequest) (stage.StageResult, error) {
	ctxErr := ctx.Err()
	result := stage.StageResult{}
	if ctxErr != nil {
		return result, errors.Join(errNoTaskCreationAgent, ctxErr)
	}
	return result, errNoTaskCreationAgent
}

// taskCreationAgent returns the agent for task's task-creation stages. Each
// call goes to the acp agent its purpose routes to, if any, else to the model.
func (w *Worker) taskCreationAgent(task models.Task, project models.Project) stage.Agent {
	var model stage.Agent = unavailableAgent{}
	switch {
	case w.stageAgent != nil:
		model = w.stageAgent
	case w.gateway != nil:
		model = stage.NewModelAgent(w.gateway)
	}
	return routedStageAgent{w: w, model: model, task: task, project: project}
}

func (w *Worker) UpdateCriteriaMet(ctx context.Context, taskID string, met []string) error {
	if w.store == nil {
		return errors.New("worker: criteria store unavailable")
	}
	if taskID == "" {
		return errors.New("worker: criteria task ID is empty")
	}
	return w.store.UpdateCriteriaMet(ctx, taskID, met)
}

func (w *Worker) RecordTaskTokenUsage(ctx context.Context, task models.Task, tokens int, details spec.UsageDetails) {
	if tokens <= 0 {
		return
	}
	if w.tokenUsageHook != nil {
		w.tokenUsageHook(tokens)
	}
	if w.tokenStore != nil && !w.disableTokenRecording {
		if err := w.tokenStore.AddTokenUsage(ctx, task.ID, tokens); err != nil {
			slog.Error("failed to persist token usage", "task_id", task.ID, "tokens", tokens, "err", err)
		}
		if err := w.tokenStore.AddUsageDetails(ctx, task.ID, details); err != nil {
			slog.Error("failed to persist usage details", "task_id", task.ID, "err", err)
		}
	}
	slog.Debug("recorded token usage", "task_id", task.ID, "tokens", tokens, "cached_tokens", details.CachedTokens, "cache_write_tokens", details.CacheWriteTokens)
	payload, _ := json.Marshal(models.TokenUsagePayload{Tokens: tokens, CachedTokens: details.CachedTokens, CacheWriteTokens: details.CacheWriteTokens, Model: details.Model})
	w.Emit(ctx, task, string(models.EventTypeTokenUsage), string(payload))
}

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
		routes:                  opts.Routes,
		acp:                     opts.ACP,
		healingEnabled:          !opts.HealingDisabled,
		maxHealingTasks:         opts.MaxHealingTasks,
		splitMaxDepth:           opts.Split.MaxDepth,
		splitMaxSubtasks:        opts.Split.MaxSubtasks,
	}
}

// setupOptionalLoaders initializes optional loaders (instructions project file,
// skills project dir, skills global dir, skills threshold, skills top K) from
// WorkerOptions. It is core-safe: no harness or host dependencies.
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

// NewWorker constructs the coordinator Worker, normalizing options and wiring
// the core hook chain, scrubber, budget tracker, batcher, and optional loaders.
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
	w.hooks = buildCoreHooks(opts, sink, scrubber, store)
	w.batcher = NewTaskBatcher(opts.Batching, w)
	w.batcher.manifest = planning.NewToolManifest(opts.ToolManifest)
	w.batcher.capabilities = opts.Capabilities
	w.setupOptionalLoaders(opts)
	return w
}

func buildCoreHooks(
	opts WorkerOptions,
	sink models.EventSink,
	scrubber sandbox.Scrubber,
	store models.KanbanStore,
) *agenthooks.HookChain {
	base := opts.Hooks
	if base == nil {
		base = agenthooks.NewHookChain()
	}
	hooks := base.Clone()
	if !opts.DisableCredentialDetection {
		hooks.RegisterPre(agenthooks.CredentialDetectionHook())
	}
	if len(opts.ToolCredentials) > 0 {
		secretStore := agenthooks.NewEnvSecretStore(opts.ToolCredentials)
		hooks.RegisterPre(agenthooks.CredentialInjectionHook(secretStore))
		hooks.RegisterSessionStart(agenthooks.CredentialValidationSessionHook(secretStore))
	}
	hooks.PrependPost(agenthooks.ScrubResultHook(scrubber))
	hooks.RegisterPost(agenthooks.InjectionResistanceHook(agenthooks.ExternalToolsSet(opts.ExternalTools)))
	hooks.RegisterPost(agenthooks.AuditHook(sink, scrubber))
	if rec, ok := store.(agenthooks.ToolCallRecorder); ok {
		hooks.RegisterPost(agenthooks.ToolUseHook(rec))
	}
	return hooks
}

func (w *Worker) Process(ctx context.Context, task models.Task) {
	defer w.recoverPanic(ctx, task)
	slog.DebugContext(ctx, "worker: processing task",
		"task_id", task.ID, "agent_id", task.AgentID, "state", task.State)
	project, profile, err := w.loadContext(ctx, task)
	if err != nil {
		slog.ErrorContext(ctx, "worker: failed to load context",
			"task_id", task.ID, "error", err)
		w.FailHard(ctx, task, err)
		return
	}
	if err := w.validateProjectWorkspace(*project); err != nil {
		slog.ErrorContext(ctx, "worker: invalid project workspace",
			"task_id", task.ID, "project_id", task.ProjectID, "error", err)
		w.FailHard(ctx, task, err)
		return
	}
	w.warnIfWorkspaceEmpty(ctx, task, project)
	running, err := w.store.MarkTaskRunning(ctx, task.ID, task.UpdatedAt, os.Getpid())
	if err != nil {
		slog.DebugContext(ctx, "worker: failed to mark running (concurrent claim?)",
			"task_id", task.ID, "error", err)
		return
	}
	task = *running
	ctx = gateway.WithHouseRules(ctx, models.LoadHouseRules(ctx, w.store))
	stopHeartbeat := w.startHeartbeat(ctx, task.ID)
	defer stopHeartbeat()
	w.dispatchProcess(ctx, task, *project, *profile)
}

// runNeedsContextInterceptor invokes the tiered needs-context interceptor if
// one is set; returns false when nil so core-only builds never divert commits.
func (w *Worker) runNeedsContextInterceptor(ctx context.Context, task models.Task, content string) bool {
	if w.needsContextInterceptor == nil {
		return false
	}
	return w.needsContextInterceptor(ctx, task, content)
}
