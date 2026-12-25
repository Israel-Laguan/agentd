package queue

import (
	"context"
	"time"
)

// Waker tells the dispatch loop that a task may be ready to start. One pending
// wake is enough: a tick claims everything that is ready. Make it with room for
// one: make(Waker, 1).
type Waker chan struct{}

// minWakeGap spaces out woken ticks: some requeues have no limit, and a task
// that fails at once must not spin the loop.
const minWakeGap = 250 * time.Millisecond

// Wake never blocks, so a store write may call it.
func (w Waker) Wake() {
	select {
	case w <- struct{}{}:
	default:
	}
}

func (d *Daemon) taskLoop(ctx context.Context) {
	defer d.wg.Done()
	wait := d.taskInterval
	timer := time.NewTimer(wait)
	defer timer.Stop()
	due, lastTick := time.Now().Add(wait), time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
			// A wake only brings the next tick forward; polling stays the fallback.
			timer.Reset(min(time.Until(due), minWakeGap-time.Since(lastTick)))
		case <-timer.C:
			lastTick = time.Now()
			var dispatched, nacked int
			panicked := guardTick("queue dispatch failed", func() (err error) {
				dispatched, nacked, err = d.dispatch(ctx)
				return err
			})
			if panicked {
				// The tick did not run to completion, so it says nothing about
				// idleness: retry at the base interval rather than back off.
				wait = d.taskInterval
			} else {
				wait = d.nextDispatchDelay(wait, dispatched, nacked)
			}
			due = time.Now().Add(wait)
			timer.Reset(wait)
		}
	}
}

func (d *Daemon) nextDispatchDelay(prev time.Duration, dispatched, nacked int) time.Duration {
	if dispatched > 0 || nacked > 0 {
		return d.taskInterval
	}
	next := prev * 2
	if next > d.maxTaskInterval {
		next = d.maxTaskInterval
	}
	return next
}

func (d *Daemon) intakeLoop(ctx context.Context) {
	defer d.wg.Done()
	ticker := time.NewTicker(d.intakeEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			guardTick("comment intake failed", func() error { return d.processComments(ctx) })
		}
	}
}

func (d *Daemon) heartbeatReconcileLoop(ctx context.Context) {
	defer d.wg.Done()
	ticker := time.NewTicker(d.heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			guardTick("heartbeat reconciliation failed", func() error { return d.reconcileHeartbeats(ctx) })
		}
	}
}

func (d *Daemon) reconcileOrphanedQueued(ctx context.Context) error {
	if d.queuedReconcileAfter <= 0 {
		return nil
	}
	_, err := d.store.ReconcileOrphanedQueued(ctx, d.queuedReconcileAfter)
	return err
}

func (d *Daemon) queuedReconcileLoop(ctx context.Context) {
	defer d.wg.Done()
	if d.queuedReconcileAfter <= 0 {
		return
	}
	interval := d.queuedReconcileAfter / 2
	if interval < d.taskInterval {
		interval = d.taskInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			guardTick("orphaned queued reconcile failed", func() error { return d.reconcileOrphanedQueued(ctx) })
		}
	}
}

func (d *Daemon) processComments(ctx context.Context) error {
	if d.intake == nil {
		return nil
	}
	refs, err := d.store.ListUnprocessedHumanComments(ctx)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := d.intake.Process(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}
