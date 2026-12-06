package controllers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentd/internal/api/controllers"
	"agentd/internal/models"
	"agentd/internal/testutil"
)

func TestProjectHandler_MaterializeStartEmptyWorkspace(t *testing.T) {
	h, _ := projectServiceTestHandler(t)
	body := `{"project_name":"empty-api","start_empty_workspace":true,"tasks":[{"temp_id":"root","title":"Root"},{"temp_id":"child","title":"Child","depends_on":["root"]}]}`
	rec := postMaterialize(t, h, body, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("Materialize code = %d body = %s", rec.Code, rec.Body.String())
	}
	_, states := parseMaterializeResponse(t, rec)
	if len(states) != 2 || states[0] != string(models.TaskStateReady) || states[1] != string(models.TaskStatePending) {
		t.Fatalf("states = %v, want READY and PENDING", states)
	}
}

// nilProjectsStore mimics the SQLite store, which scans an empty table into a nil slice.
type nilProjectsStore struct{ *testutil.FakeKanbanStore }

func (nilProjectsStore) ListProjects(context.Context) ([]models.Project, error) { return nil, nil }

// B-114: a daemon with no projects lists [] so clients can map over it.
func TestProjectHandler_ListEmptyIsArray(t *testing.T) {
	h := controllers.ProjectHandler{Store: nilProjectsStore{testutil.NewFakeStore()}}
	for _, url := range []string{"/api/v1/projects", "/api/v1/projects?include_system=true"} {
		rec := httptest.NewRecorder()
		h.List(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if !strings.Contains(rec.Body.String(), `"data":[]`) {
			t.Fatalf("%s: body = %s, want \"data\":[]", url, rec.Body.String())
		}
	}
}
