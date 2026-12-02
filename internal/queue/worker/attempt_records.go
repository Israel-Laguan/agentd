package worker

import "sync"

// attemptFailure is the first failing shell command of an agentic attempt and
// the failure it produced.
type attemptFailure struct {
	command string
	failure string
}

// attemptRecord is what the agentic path keeps for one task across its attempts
// (B-043). last is the first failing command of the attempt that finished
// before this one, nil when it had none. current is the first failing command of
// the attempt running now.
type attemptRecord struct {
	last    *attemptFailure
	current *attemptFailure
}

// attemptRecords holds the record of every task with an agentic attempt in flight
// or finished without success. The zero value is ready to use.
type attemptRecords struct {
	mu     sync.Mutex
	byTask map[string]*attemptRecord
}

// finish closes the attempt: a success forgets the task, and any other end keeps
// the attempt's first failure for the next one.
func (r *attemptRecords) finish(taskID string, succeeded bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if succeeded {
		delete(r.byTask, taskID)
		return
	}
	if rec := r.byTask[taskID]; rec != nil {
		rec.last = rec.current
		rec.current = nil
	}
}

// recordFirst keeps failure as the current attempt's first failing command, if
// the attempt has none yet.
func (r *attemptRecords) recordFirst(taskID string, failure attemptFailure) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byTask == nil {
		r.byTask = map[string]*attemptRecord{}
	}
	rec := r.byTask[taskID]
	if rec == nil {
		rec = &attemptRecord{}
		r.byTask[taskID] = rec
	}
	if rec.current == nil {
		rec.current = &failure
	}
}

// lastFailure returns the first failing command of the attempt before this one.
func (r *attemptRecords) lastFailure(taskID string) *attemptFailure {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.byTask[taskID]; rec != nil {
		return rec.last
	}
	return nil
}
