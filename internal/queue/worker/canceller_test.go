package worker

import (
	"context"
	"testing"
	"time"
)

func TestCancelRegistry(t *testing.T) {
	canceller := NewCancelRegistry()
	ctx, cancel := context.WithCancel(context.Background())
	deregister := canceller.Register("task", 1, cancel)
	if !canceller.Cancel("task", 1) {
		t.Fatal("Cancel() = false")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("context was not cancelled")
	}
	next := false
	deregisterNext := canceller.Register("task", 2, func() { next = true })
	deregister() // the first run exits after the second one registered
	if !canceller.Cancel("task", 2) || !next {
		t.Fatal("the end of the first run made the second one uncancellable")
	}
	deregisterNext()
	if canceller.Cancel("task", 2) {
		t.Fatal("Cancel() after deregister = true")
	}
}

// A stop that arrives after the task's next run registered finds only that run,
// so the next run's start must end the old one.
func TestCancelRegistryANewRunEndsTheOldOne(t *testing.T) {
	canceller := NewCancelRegistry()
	old, cancelOld := context.WithCancel(context.Background())
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	defer canceller.Register("task", 1, cancelOld)()
	defer canceller.Register("task", 2, cancelNext)()
	if old.Err() == nil || next.Err() != nil {
		t.Fatalf("old run = %v, next run = %v; want only the old one cancelled", old.Err(), next.Err())
	}
}

// B-138: a stop names the run the person saw. One for run 1 that arrives after
// run 2 registered leaves run 2 alive.
func TestCancelRegistryALateStopLeavesTheNextRunAlive(t *testing.T) {
	canceller := NewCancelRegistry()
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	defer canceller.Register("task", 1, func() {})()
	defer canceller.Register("task", 2, cancelNext)()
	if canceller.Cancel("task", 1) || next.Err() != nil {
		t.Fatalf("run 2 = %v; a stop for run 1 ended it", next.Err())
	}
	if !canceller.Cancel("task", 2) || next.Err() == nil {
		t.Fatal("a stop for run 2 left it alive")
	}
}

// B-138: a slow run 1 can register after run 2; the older run is the one to end.
func TestCancelRegistryALateOldRunDoesNotReplaceTheNewOne(t *testing.T) {
	canceller := NewCancelRegistry()
	old, cancelOld := context.WithCancel(context.Background())
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	defer canceller.Register("task", 2, cancelNext)()
	canceller.Register("task", 1, cancelOld)()
	if old.Err() == nil || next.Err() != nil {
		t.Fatalf("run 1 = %v, run 2 = %v; want only run 1 cancelled", old.Err(), next.Err())
	}
	if !canceller.Cancel("task", 2) {
		t.Fatal("run 2 is no longer registered")
	}
}
