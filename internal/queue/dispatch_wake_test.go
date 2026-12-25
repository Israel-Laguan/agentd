package queue

import (
	"testing"
	"time"

	"agentd/internal/models"
)

// wakeDaemon is a daemon over an empty board: every tick claims nothing.
func wakeDaemon(t *testing.T, interval time.Duration) (*countingStore, *Daemon) {
	t.Helper()
	store := &countingStore{queueStore: newQueueStore()}
	store.seed(0, models.TaskStateReady)
	return store, newSoakDaemon(t, store, NewProviderBreakers(), interval, interval)
}

// T-089: a wake starts a tick at once, long before the poll interval ends, and
// one that came before the loop started is not lost.
func TestAWakeStartsADispatchTickAtOnce(t *testing.T) {
	t.Parallel()
	store, d := wakeDaemon(t, time.Hour)
	d.wake.Wake()
	if claims := soakLoop(t, store, d, 100*time.Millisecond); len(claims) != 1 {
		t.Fatalf("ticks = %d, want 1 for one wake", len(claims))
	}
}

func wakeEveryMillisecond(d *Daemon) (stop func()) {
	ticker, done := time.NewTicker(time.Millisecond), make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				d.wake.Wake()
			}
		}
	}()
	return func() { ticker.Stop(); close(done) }
}

// T-089: a requeue has no retry limit in every case, so a task that is made
// READY again and again must not spin the loop.
func TestWakesAreSpacedOut(t *testing.T) {
	t.Parallel()
	store, d := wakeDaemon(t, time.Hour)
	stop := wakeEveryMillisecond(d)
	claims := soakLoop(t, store, d, 1100*time.Millisecond)
	stop()
	if len(claims) < 3 {
		t.Fatalf("ticks = %d in 1.1s of wakes, want one about every %s", len(claims), minWakeGap)
	}
	for _, gap := range consecutiveGaps(claims) {
		if gap < minWakeGap-5*time.Millisecond {
			t.Fatalf("ticks %s apart, want at least %s", gap, minWakeGap)
		}
	}
}

// T-089: polling stays the fallback, so a wake may not push a poll back.
func TestWakesDoNotDelayAPoll(t *testing.T) {
	t.Parallel()
	store, d := wakeDaemon(t, 20*time.Millisecond)
	stop := wakeEveryMillisecond(d)
	claims := soakLoop(t, store, d, 400*time.Millisecond)
	stop()
	if len(claims) < 5 {
		t.Fatalf("ticks = %d in 400ms with a 20ms poll interval", len(claims))
	}
}

// T-089: a task can become ready while the last slot is still taken, and that
// wake finds no room. So a run that ends wakes the loop, with its slot free.
func TestAFinishedRunWakesTheLoopWithItsSlotFree(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(*Daemon, []models.Task){
		"task":  func(d *Daemon, tasks []models.Task) { d.runDispatchedTask(t.Context(), tasks[0], 1, false) },
		"batch": func(d *Daemon, tasks []models.Task) { d.runDispatchedBatch(t.Context(), tasks, 1, false) },
	} {
		t.Run(name, func(t *testing.T) {
			store, d := wakeDaemon(t, time.Hour)
			store.seed(2, models.TaskStateReady)
			tasks, err := store.ClaimNextReadyTasks(t.Context(), 2)
			if err != nil {
				t.Fatal(err)
			}
			free := d.sem.Available()
			if !d.sem.Acquire(t.Context()) {
				t.Fatal("no free slot")
			}
			run(d, tasks)
			select {
			case <-d.wake:
			case <-time.After(5 * time.Second):
				t.Fatal("the run ended without a wake")
			}
			if got := d.sem.Available(); got != free {
				t.Fatalf("free slots at the wake = %d, want %d", got, free)
			}
			d.wg.Wait()
		})
	}
}
