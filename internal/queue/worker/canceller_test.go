package worker

import (
	"context"
	"testing"
	"time"
)

func TestCancelRegistry(t *testing.T) {
	canceller := NewCancelRegistry()
	ctx, cancel := context.WithCancel(context.Background())
	deregister := canceller.Register("task", cancel)
	if !canceller.Cancel("task") {
		t.Fatal("Cancel() = false")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("context was not cancelled")
	}
	next := false
	deregisterNext := canceller.Register("task", func() { next = true })
	deregister() // the first run exits after the second one registered
	if !canceller.Cancel("task") || !next {
		t.Fatal("the end of the first run made the second one uncancellable")
	}
	deregisterNext()
	if canceller.Cancel("task") {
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
	defer canceller.Register("task", cancelOld)()
	defer canceller.Register("task", cancelNext)()
	if old.Err() == nil || next.Err() != nil {
		t.Fatalf("old run = %v, next run = %v; want only the old one cancelled", old.Err(), next.Err())
	}
}
