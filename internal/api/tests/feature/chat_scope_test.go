package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentd/internal/api"
	"agentd/internal/bus"
	"agentd/internal/frontdesk"
	"agentd/internal/gateway"
	"agentd/internal/models"
	"agentd/internal/stage/intake"
)

func TestChatCompletionReturnsScopeClarification(t *testing.T) {
	store := newAPITestStore()
	gw := newAPIGateway()
	gw.scope = &intake.ScopeAnalysis{
		SingleScope: false,
		Confidence:  0.91,
		Scopes: []intake.ScopeOption{
			{ID: "backend-api", Label: "Backend API service"},
			{ID: "frontend-ui", Label: "Frontend UI"},
		},
		Reason: "distinct deliverables",
	}
	handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: gw, Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})

	body := `{"model":"agentd","messages":[{"role":"user","content":"Build backend API and frontend UI"}]}`
	resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
	assertStatus(t, resp, http.StatusOK)
	if gw.planCalls != 0 {
		t.Fatalf("GeneratePlan call count = %d, want 0", gw.planCalls)
	}

	content := decodeBody(t, resp)["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"].(string)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		t.Fatalf("clarification content is not JSON: %v", err)
	}
	if parsed["kind"] != "scope_clarification" {
		t.Fatalf("kind = %v", parsed["kind"])
	}
	scopes, ok := parsed["scopes"].([]any)
	if !ok || len(scopes) != 2 {
		t.Fatalf("scopes = %#v", parsed["scopes"])
	}
}

func TestChatCompletionApprovedScopeSkipsAnalyzer(t *testing.T) {
	store := newAPITestStore()
	gw := newAPIGateway()
	handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: gw, Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})

	body := `{"messages":[{"role":"user","content":"Build backend API and frontend UI"}],"approved_scopes":["backend-api"]}`
	resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
	assertStatus(t, resp, http.StatusOK)
	if gw.analyzeCalls != 0 {
		t.Fatalf("AnalyzeScope call count = %d, want 0", gw.analyzeCalls)
	}
	if strings.Contains(gw.lastPlanIntent, "Restrict planning") {
		t.Fatalf("scope directive leaked into the plan intent: %q", gw.lastPlanIntent)
	}
	if !strings.Contains(gw.lastPlanSystem, `Restrict planning to scope: "backend-api"`) {
		t.Fatalf("plan system prompt missing the scope restriction: %q", gw.lastPlanSystem)
	}
}

// scopeReader stands in for a model that describes the scope it was told about,
// else everything the user wrote.
type scopeReader struct{ *apiGateway }

func (g scopeReader) Generate(ctx context.Context, req gateway.AIRequest) (gateway.AIResponse, error) {
	if req.Purpose == gateway.PurposeIntakeDraftPlan {
		description := req.Messages[len(req.Messages)-1].Content
		if strings.Contains(req.Messages[0].Content, `"scope-1", labelled "User authentication service"`) {
			description = "User authentication service"
		}
		g.plan = &models.DraftPlan{ProjectName: "p", Description: description, Tasks: []models.DraftTask{{TempID: "a", Title: "t"}}}
	}
	return g.apiGateway.Generate(ctx, req)
}

// Issue 170: "scope-1" says nothing about the scope, so a planner that never
// sees its label describes the whole request.
func TestChatCompletionDescribesOnlyTheChosenScope(t *testing.T) {
	const request170 = "Build a user authentication service and build a Stripe payment gateway"
	for _, stream := range []string{"false", "true"} {
		gw := scopeReader{newAPIGateway()}
		store := newAPITestStore()
		handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: gw, Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})
		body := `{"stream":` + stream + `,"messages":[{"role":"user","content":"` + request170 + `"}],"approved_scopes":["scope-1"],"approved_scope_label":"User authentication service"}`

		resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
		assertStatus(t, resp, http.StatusOK)
		if got := resp.Body.String(); !strings.Contains(got, "User authentication service") || strings.Contains(got, "Stripe") {
			t.Fatalf("stream=%s: plan = %s, want a description of the chosen scope only", stream, got)
		}
		if gw.lastPlanIntent != request170 {
			t.Fatalf("stream=%s: plan intent = %q, want the user's text unchanged", stream, gw.lastPlanIntent)
		}
	}
}

func TestChatCompletionRejectsOverlongApprovedScope(t *testing.T) {
	store := newAPITestStore()
	handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: newAPIGateway(), Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})
	body := `{"messages":[{"role":"user","content":"Build backend API"}],"approved_scopes":["` + strings.Repeat("s", frontdesk.MaxApprovedScopeBytes+1) + `"]}`

	resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
	assertStatus(t, resp, http.StatusBadRequest)
}

func TestChatCompletionRejectsMultipleApprovedScopes(t *testing.T) {
	store := newAPITestStore()
	gw := newAPIGateway()
	handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: gw, Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})
	body := `{"messages":[{"role":"user","content":"Build backend API and frontend UI"}],"approved_scopes":["backend-api","frontend-ui"]}`

	resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
	assertStatus(t, resp, http.StatusBadRequest)
	assertNestedField(t, resp, "error", "code", "BAD_REQUEST")
}

func TestChatCompletionSingleScopeAnalyzerGeneratesPlan(t *testing.T) {
	gw := newAPIGateway()
	gw.scope = &intake.ScopeAnalysis{
		SingleScope: true,
		Confidence:  0.88,
		Scopes:      []intake.ScopeOption{{ID: "python-scraper", Label: "Python scraper"}},
		Reason:      "cohesive request",
	}
	store := newAPITestStore()
	handler := api.NewHandler(api.ServerDeps{Store: store, Gateway: gw, Bus: bus.NewInProcess(), Summarizer: frontdesk.NewStatusSummarizer(store)})
	body := `{"messages":[{"role":"user","content":"A Python script to scrape a website"}]}`

	resp := request(handler, http.MethodPost, "/v1/chat/completions", body)
	assertStatus(t, resp, http.StatusOK)
	if gw.analyzeCalls != 1 {
		t.Fatalf("AnalyzeScope call count = %d, want 1", gw.analyzeCalls)
	}
	if gw.planCalls != 1 {
		t.Fatalf("GeneratePlan call count = %d, want 1", gw.planCalls)
	}
	content := decodeBody(t, resp)["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"].(string)
	if !strings.Contains(content, "Python scraper") {
		t.Fatalf("content missing DraftPlan: %s", content)
	}
}
