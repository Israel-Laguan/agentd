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
