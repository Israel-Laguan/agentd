package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentd/internal/models"
	"agentd/internal/services"
)

func TestTaskService_PatchTask_BothFields(t *testing.T) {
	store, full := newStore()
	now := time.Now().UTC()
	store.getTask = &models.Task{
		BaseEntity:  models.BaseEntity{ID: "task-1", UpdatedAt: now},
		State:       models.TaskStateReady,
		Description: "old",
	}
	svc := services.NewTaskService(full, nil)

	next := models.TaskStateCompleted
	desc := "new desc"
	updated, err := svc.PatchTask(context.Background(), "task-1", &next, &desc)
	if err != nil {
		t.Fatalf("PatchTask: %v", err)
	}
	if updated.State != models.TaskStateCompleted {
		t.Fatalf("state = %q, want COMPLETED", updated.State)
	}
	if updated.Description != "new desc" {
		t.Fatalf("description = %q, want new desc", updated.Description)
	}
	if store.patchCalls != 1 {
		t.Fatalf("UpdateTaskPatch called %d times, want 1 (atomic single-call contract)", store.patchCalls)
	}
}

func TestTaskService_PatchTask_InvalidState(t *testing.T) {
	_, full := newStore()
	svc := services.NewTaskService(full, nil)

	bogus := models.TaskState("BOGUS")
	if _, err := svc.PatchTask(context.Background(), "task-1", &bogus, nil); !errors.Is(err, models.ErrUnknownTaskState) {
		t.Fatalf("expected ErrUnknownTaskState, got %v", err)
	}
}

func TestTaskService_PatchTask_TaskNotFound(t *testing.T) {
	store, full := newStore()
	store.getTask = nil
	svc := services.NewTaskService(full, nil)

	next := models.TaskStateCompleted
	if _, err := svc.PatchTask(context.Background(), "missing", &next, nil); !errors.Is(err, models.ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}
}

type spyCanceller struct {
	ids []string
	run int
}

func (c *spyCanceller) Cancel(id string, run int) bool {
	c.ids, c.run = append(c.ids, id), run
	return true
}

// B-135: a person's write that takes a task out of RUNNING stops its run; any
// other write, or one the store refuses, leaves runs alone.
func TestTaskService_StopsTheRunOfATaskMovedOutOfRunning(t *testing.T) {
	failed, desc := models.TaskStateFailed, "new"
	ctx := context.Background()
	patch := func(state *models.TaskState) func(*services.TaskService) error {
		return func(s *services.TaskService) error {
			_, err := s.PatchTask(ctx, "task-1", state, &desc)
			return err
		}
	}
	split := func(s *services.TaskService) error {
		_, _, err := s.Split(ctx, "task-1", []models.DraftTask{{Title: "a"}})
		return err
	}
	for name, tc := range map[string]struct {
		from   models.TaskState
		do     func(*services.TaskService) error
		want   int
		refuse error
	}{
		"patch state": {models.TaskStateRunning, patch(&failed), 1, nil},
		"update state": {models.TaskStateRunning, func(s *services.TaskService) error {
			_, err := s.UpdateTaskState(ctx, "task-1", failed)
			return err
		}, 1, nil},
		"split":            {models.TaskStateRunning, split, 1, nil},
		"refused split":    {models.TaskStateRunning, split, 0, models.ErrStateConflict},
		"description only": {models.TaskStateRunning, patch(nil), 0, nil},
		"not running":      {models.TaskStateReady, patch(&failed), 0, nil},
	} {
		t.Run(name, func(t *testing.T) {
			store, full := newStore()
			store.getTask = &models.Task{BaseEntity: models.BaseEntity{ID: "task-1", UpdatedAt: time.Now().UTC()}, State: tc.from, RunID: 3}
			store.splitErr = tc.refuse
			spy := &spyCanceller{}
			svc := services.NewTaskService(full, nil)
			svc.Canceller = spy
			if err := tc.do(svc); !errors.Is(err, tc.refuse) {
				t.Fatalf("error = %v, want %v", err, tc.refuse)
			}
			if len(spy.ids) != tc.want || tc.want == 1 && (spy.ids[0] != "task-1" || spy.run != 3) {
				t.Fatalf("cancelled = %v (run %d), want %d of run 3", spy.ids, spy.run, tc.want)
			}
		})
	}
}
