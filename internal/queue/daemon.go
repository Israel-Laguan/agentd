package queue

import (
	"context"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"agentd/internal/config"
	"agentd/internal/frontdesk"
	"agentd/internal/memory"
	"agentd/internal/models"
	"agentd/internal/queue/recovery"
	"agentd/internal/queue/safety"
	qw "agentd/internal/queue/worker"
)

type Daemon struct {
	store                    models.KanbanStore
	workspaceReset           recovery.WorkspaceResetter
	worker                   *qw.Worker
	intake                   *frontdesk.IntakeProcessor
	breaker                  *safety.CircuitBreaker
	sem                      *safety.Semaphore
	probe                    safety.PIDProbe
	sink                     models.EventSink
	taskInterval             time.Duration
	maxTaskInterval          time.Duration
	taskDeadline             time.Duration
	intakeEvery              time.Duration
	heartbeatInterval        time.Duration
	staleAfter               time.Duration
	handoffAfter             time.Duration
	outageHandoffEnabled     bool
	diskWatchdogEvery        time.Duration
	diskWatchdogSchedule     cron.Schedule
	hitlReconcileEvery       time.Duration
	hitlReconcileSchedule    cron.Schedule
	diskFreeThreshold        float64
	diskCheckPath            string
	diskStat                 func(string) (float64, error)
	librarian                *memory.Librarian
	dreamer                  *memory.DreamAgent
	curatorEvery             time.Duration
	curatorSchedule          cron.Schedule
	dreamEvery               time.Duration
	dreamSchedule            cron.Schedule
	channel                  Channel
	queuedReconcileAfter     time.Duration
	usageRetentionDays       int
	rateLimitedRequeueAfter  time.Duration
	rollingLedger            *RollingTokenLedger
	scheduler                *Scheduler
	schedulerTickEvery       time.Duration
	lastRollingLedgerRefresh time.Time
	wake                     Waker
	wg                       sync.WaitGroup
}

type DaemonOptions struct {
	MaxWorkers            int
	TaskInterval          time.Duration
	MaxTaskInterval       time.Duration
	TaskDeadline          time.Duration
	IntakeInterval        time.Duration
	HeartbeatInterval     time.Duration
	StaleAfter            time.Duration
	HandoffAfter          time.Duration
	OutageHandoffEnabled  *bool
	DiskWatchdogEvery     time.Duration
	DiskWatchdogSchedule  cron.Schedule
	HITLReconcileEvery    time.Duration
	HITLReconcileSchedule cron.Schedule
	DiskFreeThreshold     float64
	DiskCheckPath         string
	Probe                 safety.PIDProbe
	Librarian             *memory.Librarian
	Dreamer               *memory.DreamAgent
	CuratorEvery          time.Duration
	CuratorSchedule       cron.Schedule
	DreamEvery            time.Duration
	DreamSchedule         cron.Schedule
	Channel               Channel
	QueuedReconcileAfter  time.Duration
	// UsageRetentionDays deletes ai_calls and tool_calls older than this many
	// days; 0 keeps them forever (T-056).
	UsageRetentionDays      int
	RateLimitedRequeueAfter time.Duration
	RollingTokenLedger      *RollingTokenLedger
	Scheduler               *Scheduler
	SchedulerTickInterval   time.Duration
	// WorkspaceReset, when non-nil, makes boot reconcile reset recovered tasks'
	// workspaces (recovery.clean_workspace_on_recover). Nil leaves them as is.
	WorkspaceReset recovery.WorkspaceResetter
	// Wake starts a dispatch tick early when a task becomes ready (T-089).
	Wake Waker
}

func NewDaemon(
	store models.KanbanStore,
	worker *qw.Worker,
	intake *frontdesk.IntakeProcessor,
	breaker *safety.CircuitBreaker,
	sink models.EventSink,
	opts DaemonOptions,
) *Daemon {
	opts = normalizeDaemonOptions(opts)
	outageHandoffEnabled := true
	if opts.OutageHandoffEnabled != nil {
		outageHandoffEnabled = *opts.OutageHandoffEnabled
	}
	return &Daemon{
		store: store, worker: worker, intake: intake, breaker: breaker, sink: sink,
		sem: safety.NewSemaphore(opts.MaxWorkers), probe: opts.Probe,
		taskInterval: opts.TaskInterval, maxTaskInterval: opts.MaxTaskInterval,
		taskDeadline: opts.TaskDeadline, intakeEvery: opts.IntakeInterval,
		heartbeatInterval: opts.HeartbeatInterval, staleAfter: opts.StaleAfter, handoffAfter: opts.HandoffAfter,
		outageHandoffEnabled: outageHandoffEnabled,
		diskWatchdogEvery:    opts.DiskWatchdogEvery, diskWatchdogSchedule: opts.DiskWatchdogSchedule,
		hitlReconcileEvery: opts.HITLReconcileEvery, hitlReconcileSchedule: opts.HITLReconcileSchedule,
		diskFreeThreshold: opts.DiskFreeThreshold, diskCheckPath: opts.DiskCheckPath,
		diskStat:  safety.DiskFreePercent,
		librarian: opts.Librarian, dreamer: opts.Dreamer,
		curatorEvery: opts.CuratorEvery, curatorSchedule: opts.CuratorSchedule,
		dreamEvery: opts.DreamEvery, dreamSchedule: opts.DreamSchedule,
		channel:                 opts.Channel,
		queuedReconcileAfter:    opts.QueuedReconcileAfter,
		usageRetentionDays:      opts.UsageRetentionDays,
		rateLimitedRequeueAfter: opts.RateLimitedRequeueAfter,
		rollingLedger:           opts.RollingTokenLedger,
		scheduler:               opts.Scheduler,
		schedulerTickEvery:      opts.SchedulerTickInterval,
		workspaceReset:          opts.WorkspaceReset,
		wake:                    opts.Wake,
	}
}

func (d *Daemon) Start(ctx context.Context) error {
	slog.Debug("boot reconcile starting")
	if err := recovery.BootReconcile(ctx, d.store, d.probe, d.sink, d.bootOptions()...); err != nil {
		return err
	}
	logDaemonError("orphaned queued reconcile failed", d.reconcileOrphanedQueued(ctx))
	slog.Info("boot reconcile complete", "scheduler_enabled", d.scheduler != nil && d.scheduler.Enabled())

	loops := 8
	if d.scheduler != nil && d.scheduler.Enabled() {
		loops++
	}
	if d.usageRetentionDays > 0 {
		loops++
	}
	d.wg.Add(loops)
	slog.Debug("starting daemon loop", "name", "task")
	go d.taskLoop(ctx)
	slog.Debug("starting daemon loop", "name", "intake")
	go d.intakeLoop(ctx)
	slog.Debug("starting daemon loop", "name", "heartbeat_reconcile")
	go d.heartbeatReconcileLoop(ctx)
	slog.Debug("starting daemon loop", "name", "queued_reconcile")
	go d.queuedReconcileLoop(ctx)
	slog.Debug("starting daemon loop", "name", "hitl_timeout")
	go d.hitlTimeoutLoop(ctx)
	slog.Debug("starting daemon loop", "name", "disk_watchdog")
	go d.diskWatchdogLoop(ctx)
	slog.Debug("starting daemon loop", "name", "memory_curator")
	go d.memoryCuratorLoop(ctx)
	slog.Debug("starting daemon loop", "name", "dream")
	go d.dreamLoop(ctx)
	if d.scheduler != nil && d.scheduler.Enabled() {
		slog.Debug("starting daemon loop", "name", "scheduler")
		go d.schedulerLoop(ctx)
	}
	if d.usageRetentionDays > 0 {
		slog.Debug("starting daemon loop", "name", "usage_retention")
		go d.usageRetentionLoop(ctx)
	}
	slog.Info("all daemon loops started")
	<-ctx.Done()
	d.wg.Wait()
	return nil
}

func (d *Daemon) Stop() error {
	if d.worker != nil {
		return d.worker.Close()
	}
	return nil
}

func normalizeDaemonOptions(opts DaemonOptions) DaemonOptions {
	normalizeWorkerOptions(&opts)
	normalizeIntervals(&opts)
	normalizeDiskOptions(&opts)
	normalizeHITLReconcileOptions(&opts)
	normalizeMemorySchedules(&opts)
	normalizeSchedulerOptions(&opts)
	if opts.Probe == nil {
		opts.Probe = safety.GopsutilProbe{}
	}
	if opts.Wake == nil {
		opts.Wake = make(Waker, 1)
	}
	return opts
}

func normalizeWorkerOptions(opts *DaemonOptions) {
	if opts.MaxWorkers < 1 {
		opts.MaxWorkers = runtime.NumCPU() - 2
	}
	if opts.MaxWorkers < 1 {
		opts.MaxWorkers = 1
	}
}

func normalizeIntervals(opts *DaemonOptions) {
	if opts.TaskInterval <= 0 {
		opts.TaskInterval = config.DefaultCronSchedule.TaskDispatch
	}
	if opts.MaxTaskInterval <= 0 {
		opts.MaxTaskInterval = 10 * time.Second
	}
	if opts.TaskDeadline <= 0 {
		opts.TaskDeadline = 10 * time.Minute
	}
	if opts.IntakeInterval <= 0 {
		opts.IntakeInterval = config.DefaultCronSchedule.Intake
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = config.DefaultCronSchedule.Heartbeat
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = 2 * time.Minute
	}
	if opts.HandoffAfter <= 0 {
		opts.HandoffAfter = 2 * time.Minute
	}
}

func normalizeDiskOptions(opts *DaemonOptions) {
	if opts.DiskWatchdogSchedule == nil {
		opts.DiskWatchdogSchedule = config.DefaultCronSchedule.DiskWatchdog.Schedule
	}
	if opts.DiskFreeThreshold <= 0 {
		opts.DiskFreeThreshold = 10.0
	}
	if opts.DiskCheckPath == "" {
		opts.DiskCheckPath = "."
	}
}

func normalizeHITLReconcileOptions(opts *DaemonOptions) {
	if opts.HITLReconcileSchedule == nil {
		opts.HITLReconcileSchedule = config.DefaultCronSchedule.HITLReconcile.Schedule
	}
}

func normalizeMemorySchedules(opts *DaemonOptions) {
	if opts.CuratorSchedule == nil {
		opts.CuratorSchedule = config.DefaultCronSchedule.MemoryCurator.Schedule
	}
	if opts.DreamSchedule == nil {
		opts.DreamSchedule = config.DefaultCronSchedule.Dream.Schedule
	}
}

func normalizeSchedulerOptions(opts *DaemonOptions) {
	if opts.SchedulerTickInterval <= 0 {
		opts.SchedulerTickInterval = config.DefaultSchedulerTickInterval
	}
}

func logDaemonError(msg string, err error) {
	if err != nil {
		slog.Error(msg, "error", err)
	}
}

// bootOptions maps daemon settings onto boot reconcile options.
func (d *Daemon) bootOptions() []recovery.BootOption {
	if d.workspaceReset == nil {
		return nil
	}
	return []recovery.BootOption{recovery.WithWorkspaceReset(d.workspaceReset)}
}
