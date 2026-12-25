package testutil

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"agentd/internal/models"
)

func (s *FakeKanbanStore) GetTask(_ context.Context, id string) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	return &t, nil
}

func (s *FakeKanbanStore) ListTasksByProject(_ context.Context, projectID string) ([]models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []models.Task
	for _, t := range s.tasks {
		if t.ProjectID == projectID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *FakeKanbanStore) ClaimNextReadyTasks(_ context.Context, limit int) ([]models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var claimed []models.Task
	for id, t := range s.tasks {
		if len(claimed) >= limit {
			break
		}
		if wait := s.scheduled["defer:"+id]; wait.RunAfter != nil && wait.RunAfter.After(now()) {
			continue
		}
		if t.State == models.TaskStateReady {
			t.State = models.TaskStateQueued
			t.RunID++
			t.UpdatedAt = now()
			s.tasks[id] = t
			delete(s.scheduled, "defer:"+id)
			claimed = append(claimed, t)
		}
	}
	return claimed, nil
}

func (s *FakeKanbanStore) MarkTaskRunning(_ context.Context, id string, _ time.Time, pid int) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	n := now()
	t.State = models.TaskStateRunning
	t.OSProcessID = &pid
	t.StartedAt = &n
	t.LastHeartbeat = &n
	t.UpdatedAt = n
	s.tasks[id] = t
	return &t, nil
}

func (s *FakeKanbanStore) UpdateTaskHeartbeat(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return models.ErrTaskNotFound
	}
	n := now()
	t.LastHeartbeat = &n
	s.tasks[id] = t
	return nil
}

func (s *FakeKanbanStore) IncrementRetryCount(_ context.Context, id string, _ time.Time) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	t.RetryCount++
	t.UpdatedAt = now()
	s.tasks[id] = t
	return &t, nil
}

func (s *FakeKanbanStore) UpdateTaskDescription(_ context.Context, id string, expectedUpdatedAt time.Time, description string) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	if !t.UpdatedAt.Equal(expectedUpdatedAt) {
		return nil, models.ErrStateConflict
	}
	t.Description = description
	t.UpdatedAt = now()
	s.tasks[id] = t
	return &t, nil
}

func (s *FakeKanbanStore) UpdateTaskState(_ context.Context, id string, _ time.Time, next models.TaskState) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	ts := now()
	t.State = next
	t.OSProcessID = nil
	t.CompletedAt = terminalCompletedAt(next, ts)
	t.UpdatedAt = ts
	s.tasks[id] = t
	if next == models.TaskStateCompleted || next == models.TaskStateFailed {
		s.unblockBlockedParentsLocked(id)
	}
	return &t, nil
}

func (s *FakeKanbanStore) UpdateTaskResult(_ context.Context, id string, _ time.Time, result models.TaskResult) (*models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return nil, models.ErrTaskNotFound
	}
	ts := now()
	if result.Success {
		t.State = models.TaskStateCompleted
	} else {
		t.State = models.TaskStateFailed
	}
	t.CompletedAt = &ts
	t.UpdatedAt = ts
	s.tasks[id] = t
	// Mirrors finishTaskResultSideEffects: try parent unblock (HITL-aware child resolution).
	s.unblockBlockedParentsLocked(id)
	// Mirrors AppendTaskResultEvent: a non-empty payload becomes a RESULT
	// event so callers that read the committed output back (e.g. the tiered
	// verify step parsing its VerifyResult JSON) see the same artifact the
	// real store would persist.
	if strings.TrimSpace(result.Payload) != "" {
		s.events = append(s.events, models.Event{
			BaseEntity: models.BaseEntity{ID: s.nextID(), CreatedAt: ts, UpdatedAt: ts},
			ProjectID:  t.ProjectID,
			TaskID:     sql.NullString{String: id, Valid: true},
			Type:       models.EventTypeResult,
			Payload:    result.Payload,
		})
	}
	return &t, nil
}

func (s *FakeKanbanStore) ReconcileGhostTasks(_ context.Context, alivePIDs []int) ([]models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alive := pidSet(alivePIDs)
	var recovered []models.Task
	for id, t := range s.tasks {
		if t.State != models.TaskStateRunning || t.OSProcessID == nil {
			continue
		}
		if _, ok := alive[*t.OSProcessID]; ok {
			continue
		}
		t.State = models.TaskStateReady
		t.OSProcessID = nil
		s.tasks[id] = t
		recovered = append(recovered, t)
	}
	return recovered, nil
}

func (s *FakeKanbanStore) ReconcileOrphanedQueued(_ context.Context, minAge time.Duration) ([]models.Task, error) {
	if minAge <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now().Add(-minAge)
	var recovered []models.Task
	for id, t := range s.tasks {
		if t.State != models.TaskStateQueued {
			continue
		}
		if !t.UpdatedAt.Before(cutoff) {
			continue
		}
		t.State = models.TaskStateReady
		t.OSProcessID = nil
		t.LastHeartbeat = nil
		s.tasks[id] = t
		recovered = append(recovered, t)
	}
	return recovered, nil
}

func (s *FakeKanbanStore) ReconcileStaleTasks(_ context.Context, alivePIDs []int, stale time.Duration) ([]models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alive := pidSet(alivePIDs)
	cutoff := now().Add(-stale)
	var recovered []models.Task
	for id, t := range s.tasks {
		if t.State != models.TaskStateRunning {
			continue
		}
		pidAlive := false
		if t.OSProcessID != nil {
			_, pidAlive = alive[*t.OSProcessID]
		}
		heartbeatStale := t.LastHeartbeat == nil || t.LastHeartbeat.Before(cutoff)
		if pidAlive && !heartbeatStale {
			continue
		}
		t.State = models.TaskStateReady
		t.OSProcessID = nil
		t.LastHeartbeat = nil
		s.tasks[id] = t
		recovered = append(recovered, t)
	}
	return recovered, nil
}

func (s *FakeKanbanStore) BlockTaskWithSubtasks(_ context.Context, id string, _ time.Time, drafts []models.DraftTask) (*models.Task, []models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateDraftAgentIDs(drafts); err != nil {
		return nil, nil, err
	}
	t, ok := s.tasks[id]
	if !ok {
		return nil, nil, models.ErrTaskNotFound
	}
	ts := now()
	t = *s.blockParentTaskLocked(id, ts)
	children := s.addDraftTasksLocked(t.ProjectID, id, drafts)
	s.linkBreakdownRelationsLocked(id, drafts, children)
	return &t, children, nil
}

func (s *FakeKanbanStore) BlockTaskWithSubtasksAndComments(
	_ context.Context,
	id string,
	expectedUpdatedAt time.Time,
	drafts []models.DraftTask,
	comments []models.Comment,
) (*models.Task, []models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(drafts) == 0 {
		return nil, nil, models.ErrInvalidDraftPlan
	}
	if err := s.validateDraftAgentIDs(drafts); err != nil {
		return nil, nil, err
	}
	t, ok := s.tasks[id]
	if !ok {
		return nil, nil, models.ErrTaskNotFound
	}
	if !t.UpdatedAt.Equal(expectedUpdatedAt) {
		return nil, nil, models.ErrStateConflict
	}
	ts := now()
	t = *s.blockParentTaskLocked(id, ts)
	children := s.addDraftTasksLocked(t.ProjectID, id, drafts)
	s.linkBreakdownRelationsLocked(id, drafts, children)
	commentBase := ts.Add(-time.Duration(len(comments)-1) * time.Nanosecond)
	for i, c := range comments {
		commentTime := commentBase.Add(time.Duration(i) * time.Nanosecond)
		c.TaskID = id
		c.CreatedAt = commentTime
		c.UpdatedAt = commentTime
		s.comments = append(s.comments, encodeCommentPayload(c))
	}
	return &t, children, nil
}
