package controllers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentd/internal/api/controllers"
	"agentd/internal/models"
	"agentd/internal/services"
	"agentd/internal/testutil"
)

// The web board pages a project's tasks and must learn when a page is not the
// last one (B-071), so the list carries meta.has_more like the events list.
func TestTaskHandler_ListByProjectReportsHasMore(t *testing.T) {
	store := testutil.NewFakeStore()
	h := controllers.TaskHandler{Store: store, Tasks: services.NewTaskService(store, store)}
	draft := models.DraftPlan{ProjectName: "paged"}
	for i := range 3 {
		draft.Tasks = append(draft.Tasks, models.DraftTask{Title: fmt.Sprintf("t%d", i), Description: "work"})
	}
	proj, _, err := store.MaterializePlan(context.Background(), draft)
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}

	for _, tc := range []struct {
		query   string
		hasMore bool
	}{
		{"limit=2&offset=0", true},
		{"limit=2&offset=2", false},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+proj.ID+"/tasks?"+tc.query, nil)
		req.SetPathValue("id", proj.ID)
		rec := httptest.NewRecorder()
		h.ListByProject(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: code = %d body = %s", tc.query, rec.Code, rec.Body.String())
		}
		var resp struct {
			Meta struct {
				Total   int  `json:"total"`
				HasMore bool `json:"has_more"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Meta.Total != 3 || resp.Meta.HasMore != tc.hasMore {
			t.Fatalf("%s: meta = %+v, want total 3 has_more %v", tc.query, resp.Meta, tc.hasMore)
		}
	}
}

func listByProject(t *testing.T, h controllers.TaskHandler, projectID, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projectID+"/tasks?"+query, nil)
	req.SetPathValue("id", projectID)
	rec := httptest.NewRecorder()
	h.ListByProject(rec, req)
	return rec
}

func newListFixture(t *testing.T, tasks int) (controllers.TaskHandler, string) {
	t.Helper()
	store := testutil.NewFakeStore()
	h := controllers.TaskHandler{Store: store, Tasks: services.NewTaskService(store, store)}
	draft := models.DraftPlan{ProjectName: "paged"}
	for i := range tasks {
		draft.Tasks = append(draft.Tasks, models.DraftTask{Title: fmt.Sprintf("t%d", i), Description: "work"})
	}
	proj, _, err := store.MaterializePlan(context.Background(), draft)
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	return h, proj.ID
}

// B-107: an empty page encodes as [], never null.
func TestTaskHandler_ListByProjectEmptyPageIsArray(t *testing.T) {
	h, id := newListFixture(t, 1)
	rec := listByProject(t, h, id, "offset=500")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Fatalf("body = %s, want \"data\":[]", rec.Body.String())
	}
}

// B-108: a limit or offset that overflows int is a 400, not a wrapped value.
func TestTaskHandler_ListByProjectRejectsOverflow(t *testing.T) {
	h, id := newListFixture(t, 1)
	for _, q := range []string{"limit=99999999999999999999", "offset=99999999999999999999"} {
		rec := listByProject(t, h, id, q)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "VALIDATION_FAILED") {
			t.Fatalf("%s: code = %d body = %s, want 400 VALIDATION_FAILED", q, rec.Code, rec.Body.String())
		}
	}
}

// B-109: meta.per_page is the page size the store applied, not the one asked for.
func TestTaskHandler_ListByProjectReportsClampedPerPage(t *testing.T) {
	h, id := newListFixture(t, 1)
	rec := listByProject(t, h, id, "limit=1000")
	var resp struct {
		Meta struct {
			PerPage int `json:"per_page"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Meta.PerPage != 200 {
		t.Fatalf("per_page = %d, want 200 (body %s)", resp.Meta.PerPage, rec.Body.String())
	}
}
