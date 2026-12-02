package worker

import (
	agenthooks "agentd/internal/agent/hooks"
	capabilities "agentd/internal/capability"
	"agentd/internal/models"
	"agentd/internal/sandbox"
	"context"
	"log/slog"
	"slices"
	"time"
)

// MountAgenticHooks loads project-scoped and session-scoped plugins (when a
// PluginMounter is configured), adds the AllowedTools veto, and registers
// ApprovalGateHook for the profile's GatedTools plus, when
// agentic.approval_gates is enabled, its tools (see gatedTools). It returns a task-local
// HookChain and capabilities Registry that augment worker-level globals. It only
// registers into the returned values; it does not mutate worker-global state.
// Returns nil, nil when there is no mounter, allowlist or gated tools.
func (w *Worker) MountAgenticHooks(
	project models.Project, profile models.AgentProfile,
) (*agenthooks.HookChain, *capabilities.Registry) {
	var taskHooks *agenthooks.HookChain
	var taskCaps *capabilities.Registry

	// Mount project/session plugins first so their pre-hooks run before any
	// approval gate (plugin validation/observability should see the call).
	if w.pluginMounter != nil {
		if taskHooks == nil {
			taskHooks = agenthooks.NewHookChain()
		}
		if taskCaps == nil {
			taskCaps = capabilities.NewRegistry()
		}
		if project.WorkspacePath != "" {
			if err := w.pluginMounter.MountProject(project.WorkspacePath, taskHooks, taskCaps); err != nil {
				slog.Warn("failed to load project-scoped plugins",
					"workspace", project.WorkspacePath,
					"error", err,
				)
			}
		}
		if len(profile.Plugins) > 0 {
			if err := w.pluginMounter.MountSession(profile.Plugins, taskHooks, taskCaps); err != nil {
				slog.Warn("failed to load session-scoped plugins",
					"plugins", profile.Plugins,
					"error", err,
				)
			}
		}
	}

	taskHooks = withAllowlistHook(taskHooks, profile)

	if gated := w.gatedTools(profile); len(gated) > 0 {
		if taskHooks == nil {
			taskHooks = agenthooks.NewHookChain()
		}
		handler := NewBlockingApprovalHandler(w.store)
		taskHooks.RegisterPre(ApprovalGateHook(gated, handler, w.approvalGates.Timeout))
	}

	return taskHooks, taskCaps
}

// gatedTools is the profile's gated_tools plus, when agentic.approval_gates is
// enabled, its tools.
func (w *Worker) gatedTools(profile models.AgentProfile) []string {
	if !w.approvalGates.Enabled {
		return profile.GatedTools
	}
	return append(slices.Clone(profile.GatedTools), w.approvalGates.Tools...)
}

// RunSessionStart runs the worker's SessionStart hooks (e.g. credential
// validation) followed by any task-scoped hooks supplied by MountAgenticHooks.
func (w *Worker) RunSessionStart(ctx context.Context, task models.Task, project models.Project, taskHooks *agenthooks.HookChain) error {
	hc := agenthooks.HookContext{SessionID: task.ID, ProjectID: project.ID, Timestamp: time.Now(), ExecCtx: ctx}
	if w.hooks != nil {
		if err := w.hooks.RunSessionStart(hc); err != nil {
			return err
		}
	}
	if taskHooks != nil {
		return taskHooks.RunSessionStart(hc)
	}
	return nil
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
