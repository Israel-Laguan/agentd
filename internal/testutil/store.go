// Package testutil provides shared test doubles that depend only on internal/models.
package testutil

import (
	"database/sql"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentd/internal/models"
)

// FakeKanbanStore is an in-memory models.KanbanStore for cross-package tests
// that need a board without importing internal/kanban.
type FakeKanbanStore struct {
	mu       sync.Mutex
	projects map[string]models.Project
	tasks    map[string]models.Task
	// childParents maps child task ID → blocking parent task IDs (task_relations edges).
	childParents map[string][]string
	// childParentRelations maps child task ID → parent task IDs with their relation type.
	childParentRelations map[string][]parentRelation
	events               []models.Event
	comments             []commentPayloadAtRest
	memories             []models.Memory
	projectMemories      map[string][]string
	profiles             map[string]models.AgentProfile
	settings             map[string]string
	scheduled            map[string]models.ScheduledTask
	// processedComments tracks (taskID, commentEventID) pairs consumed by
	// comment intake, mirroring the COMMENT_INTAKE dedupe rows in SQLite.
	processedComments map[string]struct{}
	projectsDir       string
	nextSeq           int
}

// parentRelation tracks the relation type between a child and its parent.
type parentRelation struct {
	parentID     string
	relationType models.TaskRelationType
}

var (
	_ models.KanbanStore        = (*FakeKanbanStore)(nil)
	_ models.ScheduledTaskStore = (*FakeKanbanStore)(nil)
)

func NewFakeStore() *FakeKanbanStore {
	return &FakeKanbanStore{
		projects:             make(map[string]models.Project),
		tasks:                make(map[string]models.Task),
		childParents:         make(map[string][]string),
		childParentRelations: make(map[string][]parentRelation),
		profiles: map[string]models.AgentProfile{
			"default": {ID: "default", Name: "Default", Temperature: 0.2, SystemPrompt: sql.NullString{String: "Return JSON.", Valid: true}},
		},
		settings:          make(map[string]string),
		scheduled:         make(map[string]models.ScheduledTask),
		processedComments: make(map[string]struct{}),
		projectsDir:       filepath.Join(string(filepath.Separator), "tmp", "agentd-fake-projects"),
	}
}

func (s *FakeKanbanStore) SetProjectsDir(root string) {
	absolute, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		panic(err)
	}
	s.projectsDir = absolute
}

func (s *FakeKanbanStore) Close() error { return nil }

// Events returns a snapshot of stored events for test assertions.
func (s *FakeKanbanStore) Events() []models.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]models.Event(nil), s.events...)
}

// Tasks returns a snapshot of all tasks for test assertions.
func (s *FakeKanbanStore) Tasks() []models.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]models.Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t)
	}
	return out
}

func (s *FakeKanbanStore) nextID() string {
	s.nextSeq++
	return uuid.NewString()
}

func now() time.Time { return time.Now().UTC() }
