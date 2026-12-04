package controllers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentd/internal/models"
)

// B-111: a blank subtask title is rejected and nothing is persisted.
func TestTaskHandler_SplitRejectsBlankTitle(t *testing.T) {
	h, store := taskTestHandler()
	_, taskID := seedProjectTask(t, store)
	body := `{"subtasks":[{"title":"ok","description":"a"},{"title":"   ","description":"b"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+taskID+"/split", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", taskID)
	rec := httptest.NewRecorder()
	h.Split(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d body = %s, want 400", rec.Code, rec.Body.String())
	}
	parent, err := store.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.State == models.TaskStateBlocked {
		t.Fatalf("parent was split despite the blank title")
	}
}
