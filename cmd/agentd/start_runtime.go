package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	agenthooks "agentd/internal/agent/hooks"
	"agentd/internal/api"
	"agentd/internal/bus"
	"agentd/internal/config"
	"agentd/internal/frontdesk"
	"agentd/internal/gateway/spec"
	"agentd/internal/kanban"
	"agentd/internal/mcp"
	"agentd/internal/memory"
	"agentd/internal/models"
	"agentd/internal/queue"
	"agentd/internal/sandbox"
	"agentd/internal/services"
	"agentd/internal/stage"
)

// daemonStore makes the store stop runs and announce its writes, and rebuilds
// the project service on it: the one in deps writes through the plain store, so
// its new tasks would neither reach the board nor wake the dispatcher (T-089).
func daemonStore(cfg config.Config, store *kanban.Store, deps runtimeDeps) (*kanban.Store, runtimeDeps) {
	store = withLiveTaskNotifier(store.WithCanceller(deps.canceller), deps.bus, deps.wake)
	deps.project = newProjectService(cfg, store, deps.workspace)
	return store, deps
}

// withLiveTaskNotifier makes the store announce every committed task row change
// on the bus as a task_updated frame, so the board hears about a claim, a retry
// or a block without each caller publishing (B-074). A task the dispatcher can
// claim also wakes it (T-089).
func withLiveTaskNotifier(store *kanban.Store, eventBus bus.Bus, wake queue.Waker) *kanban.Store {
	bridge := bus.TaskBridge{Bus: eventBus}
	return store.WithTaskNotifier(func(task models.Task) {
		// Neither call blocks, so both are safe on the store's write path.
		bridge.PublishTaskUpdated(context.Background(), task)
		if task.State == models.TaskStateReady && task.Assignee == models.TaskAssigneeSystem {
			wake.Wake()
		}
	})
}

func buildStartRuntime(ctx context.Context, cfg config.Config, store models.KanbanStore, deps runtimeDeps, startOpts *startOptions) (*queue.Daemon, *http.Server, error) {
	ledger := queue.NewRollingTokenLedger(cfg.Queue.RollingTokenWindow, cfg.Queue.RollingTokenLimit)
	hydrateRollingLedger(ctx, store, ledger)
	worker, err := buildWorker(store, deps, cfg, ledger)
	if err != nil {
		return nil, nil, err
	}
	maxTasks := cfg.Gateway.MaxTasksPerPhase
	if maxTasks < 0 {
		maxTasks = 0
	}
	intake := frontdesk.NewIntakeProcessor(store, stage.NewModelAgent(deps.gateway), deps.emitter, cfg.Gateway.TruncatorImpl(deps.gateway, deps.breaker), cfg.Gateway.Truncator.MaxInputChars).WithPhaseCap(maxTasks)
	daemon, err := buildDaemon(ctx, store, worker, intake, deps, cfg, startOpts, ledger)
	if err != nil {
		_ = worker.Close() // the ACP runtime's listener and socket dir; nothing else owns them yet
		return nil, nil, err
	}
	server, err := buildAPIServer(store, deps, cfg, ledger)
	if err != nil {
		_ = worker.Close()
		return nil, nil, err
	}
	return daemon, server, nil
}

func buildWorker(store models.KanbanStore, deps runtimeDeps, cfg config.Config, ledger *queue.RollingTokenLedger) (*queue.Worker, error) {
	path := ""
	if cfg.Queue.Instructions.UserPreferencesFile != "" {
		path = filepath.Join(cfg.HomeDir, cfg.Queue.Instructions.UserPreferencesFile)
	}
	var hook func(int)
	if ledger != nil && ledger.Enabled() {
		hook = func(tokens int) { ledger.LogCall(tokens) }
	}
	opts := buildWorkerOptions(store, deps, cfg, path, hook)
	acp, err := buildACPRuntime(deps, cfg)
	if err != nil {
		return nil, err
	}
	opts.ACP = acp
	return queue.NewWorker(store, deps.gateway, deps.sandbox, deps.breaker, deps.emitter, opts), nil
}

// buildACPRuntime is what the worker runs acp agents on, the operator's
// adapters included; nil when no route names one.
func buildACPRuntime(deps runtimeDeps, cfg config.Config) (*queue.ACPRuntime, error) {
	if !queue.HasACPAgent(cfg.Gateway.Routing) {
		return nil, nil
	}
	var recorder spec.Recorder
	if deps.aiCalls != nil { // a nil *Writer in the interface would not read as nil
		recorder = deps.aiCalls
	}
	// The jail-forward binary is only wanted by an acp agent: resolve it
	// when the routes name one, not on every startup.
	forwarder, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("the agentd binary for jail-forward: %w", err)
	}
	runtime, err := queue.NewACPRuntime(cfg.Gateway.Routing, deps.sandbox, forwarder, recorder)
	if err != nil {
		return nil, err
	}
	runtime.Adapters = cfg.Gateway.Adapters
	return runtime, nil
}

func buildWorkerOptions(store models.KanbanStore, deps runtimeDeps, cfg config.Config, userPrefsPath string, tokenHook func(int)) queue.WorkerOptions {
	r := &memory.Retriever{Store: store, Cfg: cfg.Librarian}
	ts, _ := store.(queue.TokenUsageStore)
	return queue.WorkerOptions{GoldenCycleCap: cfg.Queue.GoldenCycleCap, GoldenStallCap: cfg.Queue.GoldenStallCap, ProjectsDir: cfg.ProjectsDir, MaxTasksPerPhase: cfg.Gateway.MaxTasksPerPhase, Canceller: deps.canceller, Tuner: queue.NewParameterTuner(cfg.Healing), Retriever: r, HeartbeatInterval: cfg.Cron.Heartbeat, SandboxWallTimeout: cfg.Sandbox.WallTimeout, SandboxEnvAllowlist: cfg.Sandbox.EnvAllowlist, SandboxExtraEnv: cfg.Sandbox.ExtraEnv, SandboxScrubPatterns: cfg.Sandbox.ScrubPatterns, MaxToolIterations: cfg.Queue.MaxToolIterations, TokenBudget: cfg.Queue.TokenBudget, AgenticTruncatorMax: cfg.Queue.AgenticTruncatorMax, AgenticCharacterBudget: config.EffectiveAgenticCharacterBudget(cfg.Queue.AgenticCharacterBudget, cfg.Gateway.Truncator.MaxInputChars), AgenticContext: cfg.Queue.AgenticContext, ContextTruncation: cfg.Gateway.Truncation.StrategyImpl(), InstructionsProjectFile: cfg.Queue.Instructions.ProjectFile, InstructionsUserPrefsPath: userPrefsPath, SkillsProjectDir: cfg.Queue.Skills.ProjectDir, SkillsGlobalDir: cfg.Queue.Skills.GlobalDir, SkillsThreshold: cfg.Queue.Skills.Threshold, SkillsTopK: cfg.Queue.Skills.TopK, LegacyHandoffTimeout: cfg.Queue.HITL.LegacyHandoffTimeout, ToolTimeouts: cfg.Queue.ToolTimeouts, ToolRetries: cfg.Queue.ToolRetries, ExternalTools: cfg.Agentic.ExternalTools, ToolCredentials: cfg.Agentic.ToolCredentials, DisableCredentialDetection: cfg.Agentic.DisableCredentialDetection, Audit: config.AuditConfig{Enabled: cfg.Agentic.Audit.Enabled, Path: config.ResolveAuditPath(cfg.HomeDir, cfg.Agentic.Audit.Path)}, ApprovalGates: cfg.Agentic.ApprovalGates, ContextWarningThreshold: cfg.Agentic.ContextWarningThreshold, ToolFailureStreak: cfg.Agentic.ToolFailureStreak, TokenUsageHook: tokenHook, TokenStore: ts, FileContext: cfg.Agentic.FileContext, FileContextCachePath: config.ResolveFileContextCachePath(cfg.HomeDir, cfg.Agentic.FileContext.CachePath), Planning: cfg.Agentic.Planning, Tiered: cfg.Tiered, TopicGuard: cfg.Agentic.TopicGuard, ToolManifest: cfg.Agentic.ToolManifest, Batching: cfg.Agentic.Batching, ProviderBreakers: deps.providerBreakers, HealingDisabled: !cfg.Healing.Enabled, MaxHealingTasks: cfg.Healing.MaxHealingTasks, Split: cfg.Queue.Split, Hooks: defaultToolHooks(cfg.ProjectsDir), Routes: cfg.Gateway.Routing, ProviderProbe: providerProbe(deps, cfg)}
}

// defaultToolHooks is the guard chain every worker starts from. The denylist
// refuses sudo, rm -rf /, fork bombs and path arguments that climb out of the
// calling project's workspace (projectsDir/<project id>); it was written and tested but never registered (B-065).
func defaultToolHooks(projectsDir string) *agenthooks.HookChain {
	chain := agenthooks.NewHookChain()
	chain.RegisterPre(agenthooks.DenylistHookFor(func(projectID string) string {
		return filepath.Join(projectsDir, projectID)
	}))
	return chain
}

func buildMemoryDeps(store models.KanbanStore, deps runtimeDeps, cfg config.Config) (*memory.Librarian, *memory.DreamAgent) {
	librarian := &memory.Librarian{Store: store, Gateway: deps.gateway, Breaker: deps.breaker, Sink: deps.emitter, Cfg: cfg.Librarian, HomeDir: cfg.HomeDir, ProjectsRoot: cfg.ProjectsDir}
	dreamer := &memory.DreamAgent{Store: store, Gateway: deps.gateway, Breaker: deps.breaker, Cfg: cfg.Librarian}
	return librarian, dreamer
}

func buildDaemon(ctx context.Context, store models.KanbanStore, worker *queue.Worker, intake *frontdesk.IntakeProcessor, deps runtimeDeps, cfg config.Config, opts *startOptions, ledger *queue.RollingTokenLedger) (*queue.Daemon, error) {
	var requeue time.Duration
	if cfg.Channel.RateLimit > 0 {
		requeue = time.Duration(config.NormalizedRateWindow(cfg.Channel)) * time.Second
	}
	var channel queue.Channel
	if config.ChannelGateEnabled(cfg.Channel) {
		channel = queue.NewChannelGate(cfg.Channel)
	}
	var scheduler *queue.Scheduler
	if cfg.Agentic.Scheduler.Enabled {
		var err error
		scheduler, err = queue.NewSchedulerFromConfig(ctx, store, deps.emitter, cfg.Agentic, cfg.Librarian)
		if err != nil {
			return nil, fmt.Errorf("scheduler init: %w", err)
		}
	}
	librarian, dreamer := buildMemoryDeps(store, deps, cfg)
	outage := cfg.Healing.OutageHandoffEnabled
	workspaceReset, err := recoveryWorkspaceReset(cfg, deps)
	if err != nil {
		return nil, err
	}
	parts := daemonParts{channel: channel, scheduler: scheduler, librarian: librarian, dreamer: dreamer, ledger: ledger, wake: deps.wake, requeue: requeue, outage: outage, workspaceReset: workspaceReset}
	return queue.NewDaemon(store, worker, intake, deps.breaker, deps.emitter, buildDaemonOptions(cfg, opts, parts)), nil
}

// daemonParts are the collaborators buildDaemon constructs before the daemon
// options are assembled.
type daemonParts struct {
	channel        queue.Channel
	scheduler      *queue.Scheduler
	librarian      *memory.Librarian
	dreamer        *memory.DreamAgent
	ledger         *queue.RollingTokenLedger
	wake           queue.Waker
	requeue        time.Duration
	outage         bool
	workspaceReset queue.WorkspaceResetter
}

func buildDaemonOptions(cfg config.Config, opts *startOptions, parts daemonParts) queue.DaemonOptions {
	return queue.DaemonOptions{
		OutageHandoffEnabled:    &parts.outage,
		UsageRetentionDays:      cfg.AIUsage.RetentionDays,
		WorkspaceReset:          parts.workspaceReset,
		Wake:                    parts.wake,
		MaxWorkers:              opts.workers,
		TaskInterval:            cfg.Cron.TaskDispatch,
		MaxTaskInterval:         cfg.Queue.PollMaxInterval,
		TaskDeadline:            cfg.Queue.TaskDeadline,
		IntakeInterval:          cfg.Cron.Intake,
		HeartbeatInterval:       cfg.Cron.Heartbeat,
		StaleAfter:              cfg.Heartbeat.StaleAfter,
		HandoffAfter:            cfg.Breaker.HandoffAfter,
		DiskWatchdogEvery:       cfg.Cron.DiskWatchdog.Every,
		DiskWatchdogSchedule:    cfg.Cron.DiskWatchdog.Schedule,
		HITLReconcileEvery:      cfg.Cron.HITLReconcile.Every,
		HITLReconcileSchedule:   cfg.Cron.HITLReconcile.Schedule,
		DiskFreeThreshold:       cfg.Disk.FreeThresholdPercent,
		DiskCheckPath:           cfg.HomeDir,
		SchedulerTickInterval:   cfg.Agentic.Scheduler.TickInterval,
		Librarian:               parts.librarian,
		Dreamer:                 parts.dreamer,
		CuratorEvery:            cfg.Cron.MemoryCurator.Every,
		CuratorSchedule:         cfg.Cron.MemoryCurator.Schedule,
		DreamEvery:              cfg.Cron.Dream.Every,
		DreamSchedule:           cfg.Cron.Dream.Schedule,
		Channel:                 parts.channel,
		QueuedReconcileAfter:    cfg.Queue.QueuedReconcileAfter,
		RateLimitedRequeueAfter: parts.requeue,
		RollingTokenLedger:      parts.ledger,
		Scheduler:               parts.scheduler,
	}
}

func buildAPIServer(store models.KanbanStore, deps runtimeDeps, cfg config.Config, ledger *queue.RollingTokenLedger) (*http.Server, error) {
	retriever := &memory.Retriever{Store: store, Cfg: cfg.Librarian}
	summarizer := frontdesk.NewStatusSummarizer(store)
	stash := &frontdesk.FileStash{Dir: cfg.UploadsDir, StashThreshold: cfg.Gateway.Truncation.StashThreshold}
	board, _ := any(store).(models.KanbanBoardContract)
	tasks := services.NewTaskService(store, board)
	tasks.Canceller = deps.canceller
	system := services.NewSystemService(summarizer, breakerProbe{breaker: deps.breaker})
	aiUsage := newAIUsageService(store, deps)
	system.Resetter = breakerProbe{breaker: deps.breaker}
	system.ProviderBreakers = providerBreakersProbe{pb: deps.providerBreakers}
	if tc, ok := store.(services.TokenCounter); ok {
		system.TokenCounter = tc
	}
	if ledger != nil {
		system.RollingBudget = rollingBudgetProbe{ledger: ledger, window: cfg.Queue.RollingTokenWindow}
	}
	providers, err := cfg.Gateway.ProviderConfigs()
	if err != nil {
		return nil, fmt.Errorf("gateway provider configs: %w", err)
	}
	var mcpHandler http.Handler
	if cfg.MCP.Enabled && (cfg.MCP.Transport == "http" || cfg.MCP.Transport == "both") {
		board := mcp.New(store)
		board.Canceller = deps.canceller
		mcpHandler = board.HTTPHandler()
	}
	return api.NewServer(api.ServerDeps{Addr: cfg.API.Address, Store: store, Gateway: deps.gateway, Bus: deps.bus, Project: deps.project, Tasks: tasks, System: system, AIUsage: aiUsage, Summarizer: summarizer, FileStash: stash, Truncator: cfg.Gateway.TruncatorImpl(deps.gateway, deps.breaker), Budget: cfg.Gateway.Truncator.MaxInputChars, Retriever: retriever, MaterializeToken: cfg.API.MaterializeToken, AllowedHosts: cfg.API.AllowedHosts, UIOrigin: cfg.API.UIOrigin, ProviderConfigs: providers, MCPHandler: mcpHandler, Scrubber: sandbox.NewScrubber(cfg.Sandbox.ScrubPatterns), MaxTasksPerPhase: cfg.Gateway.MaxTasksPerPhase}), nil
}

// newAIUsageService builds the report service, or nil when the store keeps no
// ai_calls (the route then answers 503 UNAVAILABLE).
func newAIUsageService(store models.KanbanStore, deps runtimeDeps) *services.AIUsageService {
	source, ok := store.(services.AIUsageSource)
	if !ok {
		return nil
	}
	if deps.aiCalls == nil {
		return services.NewAIUsageService(source, nil)
	}
	return services.NewAIUsageService(source, deps.aiCalls)
}

// providerProbe is the one cheap provider request an ACP completion runs on a
// HALF_OPEN global breaker (T-076): the warmup call agentd makes at start.
func providerProbe(deps runtimeDeps, cfg config.Config) func(context.Context) error {
	if deps.gateway == nil {
		return nil
	}
	return func(ctx context.Context) error { return config.WarmupLLM(ctx, deps.gateway, cfg.Gateway) }
}
