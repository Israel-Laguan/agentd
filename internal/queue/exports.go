// Package queue re-exports selected symbols from queue subpackages for stable
// imports from cmd and integration tests rooted at internal/queue.
package queue

import (
	agenthooks "agentd/internal/agent/hooks"
	"agentd/internal/queue/planning"
	"agentd/internal/queue/recovery"
	"agentd/internal/queue/runaudit"
	"agentd/internal/queue/safety"
	qw "agentd/internal/queue/worker"
	"agentd/internal/sandbox"
)

type PIDProbe = safety.PIDProbe
type StaticPIDProbe = safety.StaticPIDProbe
type GopsutilProbe = safety.GopsutilProbe

// BootReconcile re-exports recovery.BootReconcile for stable imports from cmd
// and integration tests rooted at internal/queue.
var BootReconcile = recovery.BootReconcile

// WorkspaceResetter re-exports recovery.WorkspaceResetter for cmd wiring.
type WorkspaceResetter = recovery.WorkspaceResetter

const (
	RebootRecoveryHandoffEventType = recovery.RebootRecoveryHandoffEventType
	HeartbeatReconcileEventType    = recovery.HeartbeatReconcileEventType
)

type Worker = qw.Worker
type WorkerOptions = qw.WorkerOptions
type TokenUsageStore = qw.TokenUsageStore
type ACPRuntime = qw.ACPRuntime
type ACPRun = qw.ACPRun

var NewWorker = qw.NewWorker
var NewHostWorker = qw.NewHostWorker
var NewACPRuntime = qw.NewACPRuntime
var HasACPAgent = qw.HasACPAgent

// EnsureAuditFile creates the audit file at path and writes a daemon_start marker.
// Call at daemon startup when agentic.audit.enabled is true.
var EnsureAuditFile = runaudit.EnsureAuditFile

// ValidateToolCredentials checks that every mapped env var in toolCredentials is set.
func ValidateToolCredentials(toolCredentials map[string]string) error {
	if len(toolCredentials) == 0 {
		return nil
	}
	return agenthooks.NewEnvSecretStore(toolCredentials).Validate()
}

const DefaultWorkerMaxRetries = qw.DefaultMaxRetries

type HealingAction = planning.HealingAction

const (
	HealingActionTune  = planning.HealingActionTune
	HealingActionSplit = planning.HealingActionSplit
	HealingActionHuman = planning.HealingActionHuman
)

var IsPhasePlanningTask = planning.IsPhasePlanningTask

var NextPhaseNumber = planning.NextPhaseNumber

// RetitlePhaseContinuationTasks re-exports planning.RetitlePhaseContinuationTasks.
var RetitlePhaseContinuationTasks = planning.RetitlePhaseContinuationTasks

const (
	HealingStepLowerTemperature = planning.HealingStepLowerTemperature
	HealingStepIncreaseContext  = planning.HealingStepIncreaseContext
	HealingStepCompressContext  = planning.HealingStepCompressContext
	HealingStepUpgradeModel     = planning.HealingStepUpgradeModel
	HealingStepSplitTask        = planning.HealingStepSplitTask
	HealingStepHumanHandoff     = planning.HealingStepHumanHandoff
)

var BuildSandboxEnv = sandbox.BuildSandboxEnv

type CancelRegistry = qw.CancelRegistry

var NewCancelRegistry = qw.NewCancelRegistry

type TaskRunner = qw.TaskRunner

var NewTaskRunner = qw.NewTaskRunner

type CircuitBreaker = safety.CircuitBreaker
type BreakerState = safety.BreakerState

const (
	BreakerClosed          = safety.BreakerClosed
	BreakerOpen            = safety.BreakerOpen
	BreakerHalfOpen        = safety.BreakerHalfOpen
	AdmissionDenied        = safety.AdmissionDenied
	AdmissionProbeInFlight = safety.AdmissionProbeInFlight
	// AdmissionGranted: the breaker is CLOSED, so Admit took no probe slot.
	// Re-exported with the rest so a queue-only caller can tell "closed" from
	// "half-open probe already in flight" and gate on the difference.
	AdmissionGranted = safety.AdmissionGranted
	AdmissionProbe   = safety.AdmissionProbe
)

var NewCircuitBreaker = safety.NewCircuitBreaker
var NewCircuitBreakerWithTimeout = safety.NewCircuitBreakerWithTimeout

type ProviderBreakers = safety.ProviderBreakers
type ProviderBreakerEntry = safety.ProviderBreakerEntry

var NewProviderBreakers = safety.NewProviderBreakers
var NewProviderBreakersWithTimeout = safety.NewProviderBreakersWithTimeout

// DefaultBreakerTimeout matches the circuit breaker open-state timeout.
const DefaultBreakerTimeout = safety.DefaultBreakerTimeout

// DefaultBreakerFailures matches how many provider failures open the breaker.
const DefaultBreakerFailures = safety.DefaultBreakerFailures

var NewSemaphore = safety.NewSemaphore

type Semaphore = safety.Semaphore

type ParameterTuner = planning.ParameterTuner

var NewParameterTuner = planning.NewParameterTuner

type ChannelGateExport = ChannelGate

var NewChannelGateExport = NewChannelGate
