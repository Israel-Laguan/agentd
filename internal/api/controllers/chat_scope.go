package controllers

import (
	"errors"

	"agentd/internal/frontdesk"
	"agentd/internal/stage/intake"
)

// scopes are the approved scopes as the planner takes them.
func (r chatRequest) scopes() []intake.ScopeOption {
	scopes := make([]intake.ScopeOption, len(r.ApprovedScopes))
	for i, id := range r.ApprovedScopes {
		scopes[i] = intake.ScopeOption{ID: id, Label: r.ApprovedScopeLabel}
	}
	return scopes
}

// approvedScopeMessage is the client-facing text for a refused approved_scopes
// value, or "" when err is not one.
func approvedScopeMessage(err error) string {
	switch {
	case errors.Is(err, frontdesk.ErrMultipleApprovedScopes):
		return "send one turn per scope using approved_scopes with exactly one entry"
	case errors.Is(err, frontdesk.ErrApprovedScopeTooLong):
		return "approved_scopes entry is too long"
	}
	return ""
}
