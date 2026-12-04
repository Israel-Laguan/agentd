package testutil

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"agentd/internal/models"
)

var _ models.ProjectMemoryStore = (*FakeKanbanStore)(nil)

func (s *FakeKanbanStore) AppendProjectMemories(_ context.Context, projectID string, entries []string, maxChars int) error {
	if strings.TrimSpace(projectID) == "" {
		return fmt.Errorf("project_id is required")
	}
	if len(entries) == 0 {
		return nil
	}
	for _, entry := range entries {
		if maxChars > 0 && utf8.RuneCountInString(entry) > maxChars {
			return fmt.Errorf("project memory entry exceeds character limit %d", maxChars)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.projectMemories == nil {
		s.projectMemories = make(map[string][]string)
	}
	all := append(append([]string(nil), s.projectMemories[projectID]...), entries...)
	if maxChars > 0 {
		total := 0
		keepFrom := len(all)
		for i := len(all) - 1; i >= 0; i-- {
			cost := utf8.RuneCountInString(all[i])
			if keepFrom < len(all) {
				cost++
			}
			if total+cost > maxChars {
				break
			}
			total += cost
			keepFrom = i
		}
		all = all[keepFrom:]
	}
	s.projectMemories[projectID] = all
	return nil
}

func (s *FakeKanbanStore) ListProjectMemories(_ context.Context, projectID string) ([]string, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.projectMemories[projectID]
	out := make([]string, len(src))
	copy(out, src)
	return out, nil
}
