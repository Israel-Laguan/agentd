package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentd/internal/api"
	"agentd/internal/bus"
	"agentd/internal/frontdesk"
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
