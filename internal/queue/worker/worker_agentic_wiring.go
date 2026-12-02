package worker

// Harness wiring (T-082). The pieces below are harness-only: the builtin
// agentic engine's state, its construction, and the loop-result types. They
// live in this host file, which T-071 moves out of agentd; core worker files
// neither import harness packages nor hold these types on Worker.

import (
	"log/slog"
	"runtime"
	"sync"
	"weak"

	"agentd/internal/capabilities"
	"agentd/internal/gateway"
	"agentd/internal/gateway/spec"
	"agentd/internal/models"
	"agentd/internal/queue/safety"
	"agentd/internal/sandbox"

	agentcontext "agentd/internal/agent/context"
	wfilecontext "agentd/internal/agent/filecontext"
	agenthooks "agentd/internal/agent/hooks"
	agentruntime "agentd/internal/agent/runtime"
	wsession "agentd/internal/agent/session"
	wskills "agentd/internal/agent/skills"
	agenttools "agentd/internal/agent/tools"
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
		routes:                  opts.Routes,
		acp:                     opts.ACP,
		healingEnabled:          !opts.HealingDisabled,
		maxHealingTasks:         opts.MaxHealingTasks,
		splitMaxDepth:           opts.Split.MaxDepth,
		splitMaxSubtasks:        opts.Split.MaxSubtasks,
	}
}

// harnessStates holds each Worker's harness state, so the core Worker struct
// holds none (T-082). Keys are weak and a cleanup drops the entry once the
// Worker is collected.
var harnessStates sync.Map // weak.Pointer[Worker] -> *harnessState

// h returns w's harness state, creating it on first use.
func (w *Worker) h() *harnessState {
	key := weak.Make(w)
	if s, ok := harnessStates.Load(key); ok {
		return s.(*harnessState)
	}
	s, loaded := harnessStates.LoadOrStore(key, &harnessState{})
	if !loaded {
		runtime.AddCleanup(w, func(k weak.Pointer[Worker]) { harnessStates.Delete(k) }, key)
	}
	return s.(*harnessState)
}
