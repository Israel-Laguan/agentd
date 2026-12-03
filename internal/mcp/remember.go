package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentd/internal/models"
)

const (
	rememberMaxEntriesPerCall = 5
	rememberMaxEntryChars     = 200
	rememberMaxTotalChars     = 4000
)

func validateRememberEntries(entries []string) ([]string, error) {
	if len(entries) == 0 {
		return nil, errors.New("at least 1 entry is required")
	}
	if len(entries) > rememberMaxEntriesPerCall {
		return nil, fmt.Errorf("at most %d entries allowed per call (got %d)", rememberMaxEntriesPerCall, len(entries))
	}
	clean := make([]string, len(entries))
	for i, entry := range entries {
		if strings.ContainsAny(entry, "\r\n") {
			return nil, fmt.Errorf("entry %d must be a single line", i+1)
		}
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			return nil, fmt.Errorf("entry %d must not be empty", i+1)
		}
		if n := utf8.RuneCountInString(trimmed); n > rememberMaxEntryChars {
			return nil, fmt.Errorf("entry %d exceeds %d characters (got %d)", i+1, rememberMaxEntryChars, n)
		}
		clean[i] = trimmed
	}
	return clean, nil
}

func (s *Session) registerRemember() {
	type input struct {
		Entries []string `json:"entries" jsonschema:"1 to 5 concise one-line project lessons (at most 200 characters each)"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "remember",
		Description: "Append 1 to 5 one-line project lessons (at most 200 characters each) to agentd's curated project memory.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		entries, err := validateRememberEntries(in.Entries)
		if err != nil {
			return errorResult(err), nil, nil
		}
		memStore, ok := s.store.(models.ProjectMemoryStore)
		if !ok {
			return errorResult(errors.New("project memory store is not configured")), nil, nil
		}
		if err := memStore.AppendProjectMemories(ctx, s.cfg.ProjectID, entries, rememberMaxTotalChars); err != nil {
			return errorResult(err), nil, nil
		}
		return textResult(map[string]any{"status": "recorded", "count": len(entries)}), nil, nil
	})
}
