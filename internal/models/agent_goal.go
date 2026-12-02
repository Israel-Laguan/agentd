package models

import "strings"

// AgentGoal is a structured description of the desired end state that
// persists across all turns and against which progress can be measured.
type AgentGoal struct {
	Description       string   `json:"description"`
	SuccessCriteria   []string `json:"success_criteria"`
	Constraints       []string `json:"constraints"`
	CompletedCriteria []string `json:"completed_criteria"`
	BlockedCriteria   []string `json:"blocked_criteria"`
	TurnsActive       int      `json:"turns_active"`
}

// ProgressRatio returns the fraction of success criteria that have
// been completed. Returns 0 when there are no success criteria.
func (g *AgentGoal) ProgressRatio() float64 {
	if len(g.SuccessCriteria) == 0 {
		return 0
	}
	return float64(len(g.CompletedCriteria)) / float64(len(g.SuccessCriteria))
}

// IsStalled returns true when the goal has been active for more than
// the given threshold turns with less than 10% progress.
func (g *AgentGoal) IsStalled(threshold int) bool {
	active := g.TurnsActive > threshold
	lowProgress := g.ProgressRatio() < 0.1
	return active && lowProgress
}

// MarkCompleted adds criteria to the completed set, de-duplicating
// against already-completed entries.
func (g *AgentGoal) MarkCompleted(criteria []string) {
	allowed := g.successCriteriaSet()
	seen := make(map[string]struct{}, len(g.CompletedCriteria))
	for _, c := range g.CompletedCriteria {
		seen[c] = struct{}{}
	}
	var completed []string
	for _, c := range criteria {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, ok := allowed[c]; !ok {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		g.CompletedCriteria = append(g.CompletedCriteria, c)
		completed = append(completed, c)
	}
	g.removeFromBlocked(completed)
}

// MarkBlocked adds criteria to the blocked set, de-duplicating and
// excluding any criteria that are already completed.
func (g *AgentGoal) MarkBlocked(criteria []string) {
	allowed := g.successCriteriaSet()
	completed := make(map[string]struct{}, len(g.CompletedCriteria))
	for _, c := range g.CompletedCriteria {
		completed[c] = struct{}{}
	}
	seen := make(map[string]struct{}, len(g.BlockedCriteria))
	for _, c := range g.BlockedCriteria {
		seen[c] = struct{}{}
	}
	for _, c := range criteria {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, ok := allowed[c]; !ok {
			continue
		}
		if _, ok := completed[c]; ok {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		g.BlockedCriteria = append(g.BlockedCriteria, c)
	}
}

func (g *AgentGoal) successCriteriaSet() map[string]struct{} {
	allowed := make(map[string]struct{}, len(g.SuccessCriteria))
	for _, c := range g.SuccessCriteria {
		if v := strings.TrimSpace(c); v != "" {
			allowed[v] = struct{}{}
		}
	}
	return allowed
}

func (g *AgentGoal) removeFromBlocked(criteria []string) {
	remove := make(map[string]struct{}, len(criteria))
	for _, c := range criteria {
		remove[strings.TrimSpace(c)] = struct{}{}
	}
	filtered := make([]string, 0, len(g.BlockedCriteria))
	for _, c := range g.BlockedCriteria {
		if _, ok := remove[c]; !ok {
			filtered = append(filtered, c)
		}
	}
	g.BlockedCriteria = filtered
}

// GoalFromTask extracts a goal from a task's SuccessCriteria and
// description. Returns nil when no success criteria are present.
func GoalFromTask(task Task) *AgentGoal {
	if len(task.SuccessCriteria) == 0 {
		return nil
	}
	allowed, criteria := normalizeSuccessCriteria(task.SuccessCriteria)
	if len(criteria) == 0 {
		return nil
	}
	return &AgentGoal{
		Description:       task.Description,
		SuccessCriteria:   criteria,
		CompletedCriteria: persistedCriteriaMet(allowed, task.CriteriaMet),
	}
}

func normalizeSuccessCriteria(raw []string) (map[string]struct{}, []string) {
	seen := make(map[string]struct{}, len(raw))
	criteria := make([]string, 0, len(raw))
	for _, c := range raw {
		v := strings.TrimSpace(c)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		criteria = append(criteria, v)
	}
	return seen, criteria
}

func persistedCriteriaMet(allowed map[string]struct{}, stored []string) []string {
	met := make([]string, 0, len(stored))
	seenMet := make(map[string]struct{}, len(stored))
	for _, c := range stored {
		v := strings.TrimSpace(c)
		if v == "" {
			continue
		}
		if _, ok := allowed[v]; !ok {
			continue
		}
		if _, ok := seenMet[v]; ok {
			continue
		}
		seenMet[v] = struct{}{}
		met = append(met, v)
	}
	return met
}
