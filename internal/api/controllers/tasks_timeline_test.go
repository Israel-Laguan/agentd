package controllers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentd/internal/models"
)

// The timeline endpoint replays only TIMELINE rows, in order, and the plain
// events list leaves them out so they cannot crowd out the other events.
func TestTaskTimelineEndpointReplaysOnlyTimelineRows(t *testing.T) {
	h, store := taskTestHandler()
	_, taskID := seedProjectTask(t, store)
	project := store.Tasks()[0].ProjectID
	for _, e := range []struct {
		t models.EventType
		p string
	}{{models.EventTypeTimeline, "one"}, {models.EventTypeLog, "log"}, {models.EventTypeTimeline, "two"}} {
		if err := store.AppendEvent(context.Background(), models.Event{ProjectID: project, TaskID: sql.NullString{String: taskID, Valid: true}, Type: e.t, Payload: e.p}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(handler http.HandlerFunc) []string {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/timeline", nil)
		req.SetPathValue("id", taskID)
		rec := httptest.NewRecorder()
		handler(rec, req)
		var body struct {
			Data []struct {
				Payload string `json:"payload"`
			} `json:"data"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
		}
		var out []string
		for _, e := range body.Data {
			out = append(out, e.Payload)
		}
		return out
	}
	if got := get(h.ListTimeline); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("timeline = %v, want [one two]", got)
	}
	if got := get(h.ListEvents); len(got) != 1 || got[0] != "log" {
		t.Fatalf("events = %v, want [log]", got)
	}
}
