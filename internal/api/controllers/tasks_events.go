package controllers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentd/internal/api/httpx"
	"agentd/internal/models"
	"agentd/internal/sandbox"
)

const (
	defaultTaskEventLimit = 100
	maxTaskEventLimit     = 200
	// The timeline is read whole to replay an attempt, so its window is wider.
	defaultTimelineLimit = 500
	maxTimelineLimit     = 2000
	maxTaskEventPayload  = 16 * 1024
)

var defaultTaskEventScrubber = sandbox.NewScrubber(nil)

type taskEventResponse struct {
	ID               string           `json:"id"`
	ProjectID        string           `json:"project_id"`
	TaskID           string           `json:"task_id,omitempty"`
	Type             models.EventType `json:"type"`
	Payload          string           `json:"payload"`
	PayloadTruncated bool             `json:"payload_truncated,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// ListEvents serves GET /tasks/{id}/events, which leaves a task's TIMELINE rows
// out, and GET /tasks/{id}/timeline (T-061), which replays only them in order.
// Both return the newest rows up to ?limit=, and meta.has_more says older ones exist.
func (h TaskHandler) ListEvents(w http.ResponseWriter, r *http.Request) {
	timeline := strings.HasSuffix(r.URL.Path, "/timeline")
	if h.Store == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, httpx.CodeUnavailable, "task store is not configured")
		return
	}
	taskID := r.PathValue("id")
	if _, err := h.Store.GetTask(r.Context(), taskID); err != nil {
		httpx.WriteMappedError(w, err)
		return
	}
	defLimit, maxLimit := defaultTaskEventLimit, maxTaskEventLimit
	if timeline {
		defLimit, maxLimit = defaultTimelineLimit, maxTimelineLimit
	}
	limit, err := parseTaskEventLimit(r, defLimit, maxLimit)
	if err != nil {
		httpx.WriteValidationError(w, http.StatusBadRequest, httpx.CodeValidation,
			"invalid event query parameters", []string{err.Error()})
		return
	}
	list := h.Store.ListEventsByTask
	if timeline {
		lister, ok := h.Store.(models.TimelineLister)
		if !ok {
			httpx.WriteError(w, http.StatusServiceUnavailable, httpx.CodeUnavailable, "task store has no timeline")
			return
		}
		list = lister.ListTimelineByTask
	}
	events, err := list(r.Context(), taskID)
	if err != nil {
		httpx.WriteMappedError(w, err)
		return
	}
	total := len(events)
	start := 0
	if total > limit {
		start = total - limit
	}
	selected := events[start:]
	out := make([]taskEventResponse, 0, len(selected))
	for _, event := range selected {
		out = append(out, representTaskEvent(event, h.eventScrubber()))
	}
	hasMore := start > 0
	httpx.WriteSuccess(w, http.StatusOK, out, &httpx.Meta{
		Page: 1, PerPage: len(out), Total: total, HasMore: hasMore, Truncated: hasMore,
	})
}

func parseTaskEventLimit(r *http.Request, def, maxLimit int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return def, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxLimit {
		return 0, &invalidTaskEventLimitError{max: maxLimit}
	}
	return limit, nil
}

type invalidTaskEventLimitError struct{ max int }

func (e *invalidTaskEventLimitError) Error() string {
	return fmt.Sprintf("limit must be an integer between 1 and %d", e.max)
}

func (h TaskHandler) eventScrubber() sandbox.Scrubber {
	if h.Scrubber != nil {
		return h.Scrubber
	}
	return defaultTaskEventScrubber
}

func representTaskEvent(event models.Event, scrubber sandbox.Scrubber) taskEventResponse {
	payload, truncated := boundedEventPayload(scrubber.Scrub(event.Payload))
	taskID := ""
	if event.TaskID.Valid {
		taskID = event.TaskID.String
	}
	return taskEventResponse{
		ID: event.ID, ProjectID: event.ProjectID, TaskID: taskID, Type: event.Type,
		Payload: payload, PayloadTruncated: truncated,
		CreatedAt: event.CreatedAt, UpdatedAt: event.UpdatedAt,
	}
}

func boundedEventPayload(payload string) (string, bool) {
	if len(payload) <= maxTaskEventPayload {
		return payload, false
	}
	limit := maxTaskEventPayload
	for i := 0; i < utf8.UTFMax && limit > 0 && !utf8.RuneStart(payload[limit]); i++ {
		limit--
	}
	return strings.ToValidUTF8(payload[:limit], "\uFFFD"), true
}
