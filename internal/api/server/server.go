package server

import (
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"agentd/internal/api/controllers"
	"agentd/internal/api/httpx"
	"agentd/internal/api/sse"
	"agentd/internal/bus"
	"agentd/internal/frontdesk"
	"agentd/internal/gateway"
	"agentd/internal/gateway/spec"
	"agentd/internal/memory"
	"agentd/internal/models"
	"agentd/internal/sandbox"
	"agentd/internal/services"
	"agentd/internal/stage"
)

// ServerDeps bundles dependencies for the HTTP API.
type ServerDeps struct {
	Addr             string
	Store            models.KanbanStore
	Gateway          gateway.AIGateway
	Bus              bus.Bus
	Project          *services.ProjectService
	MaterializeToken string
	AllowedHosts     []string // extra Host header values accepted besides loopback
	UIOrigin         string   // web UI origin trusted for CORS and writes; empty trusts none
	Tasks            *services.TaskService
	System           *services.SystemService
	Agents           *services.AgentService
	AIUsage          *services.AIUsageService // optional: built from Store when it records AI calls
	Summarizer       *frontdesk.StatusSummarizer
	FileStash        *frontdesk.FileStash
	Truncator        gateway.Truncator
	Budget           int
	Hub              *sse.Hub
	Retriever        *memory.Retriever
	ProviderConfigs  []spec.ProviderConfig
	MCPHandler       http.Handler     // optional: MCP board-export HTTP handler
	Scrubber         sandbox.Scrubber // redacts event payloads served by the API; nil uses the built-in patterns
	// MaxTasksPerPhase caps the tasks in one generated plan (gateway.max_tasks_per_phase).
	MaxTasksPerPhase int
}

// NewHandler builds the API mux.
func NewHandler(deps ServerDeps) http.Handler {
	mux := http.NewServeMux()
	projects := controllers.ProjectHandler{
		Store: deps.Store, Service: deps.Project,
		MaterializeToken: deps.MaterializeToken,
	}
	tasks := newTaskHandler(deps)
	chat := controllers.ChatHandler{
		Planner: &frontdesk.Planner{
			Agent: stage.NewModelAgent(deps.Gateway), Summarizer: deps.Summarizer,
			MaxTasksPerPhase: deps.MaxTasksPerPhase,
			SettingsStore:    deps.Store,
			Stash:            deps.FileStash, Truncator: deps.Truncator, Budget: deps.Budget,
		},
		Retriever: deps.Retriever,
	}
	stream := sse.Handler{Bus: deps.Bus, Hub: deps.Hub}

	preferences := controllers.PreferencesHandler{Store: deps.Store}
	system := controllers.SystemHandler{System: resolveSystemService(deps)}
	agents := controllers.AgentHandler{Service: resolveAgentService(deps)}
	gway := controllers.GatewayHandler{Configs: toProviderEntries(deps.ProviderConfigs)}

	mux.HandleFunc("GET /api/v1/projects", projects.List)
	mux.HandleFunc("GET /api/v1/projects/{id}", projects.Get)
	mux.HandleFunc("GET /api/v1/projects/{id}/tasks", tasks.ListByProject)
	mux.HandleFunc("POST /api/v1/projects/materialize", projects.Materialize)
	mux.HandleFunc("POST /api/v1/projects/{id}/workspace/ready", projects.WorkspaceReady)
	mux.HandleFunc("GET /api/v1/tasks/{id}/comments", tasks.ListComments)
	mux.HandleFunc("POST /api/v1/tasks/{id}/comments", tasks.AddComment)
	registerTaskEventRoutes(mux, tasks)
	mux.HandleFunc("POST /api/v1/tasks/{id}/human-resolution", tasks.ResolveHumanHandoff)
	mux.HandleFunc("PATCH /api/v1/tasks/{id}", tasks.Patch)
	mux.HandleFunc("POST /api/v1/tasks/{id}/assign", tasks.Assign)
	mux.HandleFunc("POST /api/v1/tasks/{id}/split", tasks.Split)
	mux.HandleFunc("POST /api/v1/tasks/{id}/retry", tasks.Retry)
	mux.HandleFunc("GET /api/v1/agents", agents.List)
	mux.HandleFunc("GET /api/v1/agents/{id}", agents.Get)
	mux.HandleFunc("POST /api/v1/agents", agents.Create)
	mux.HandleFunc("PATCH /api/v1/agents/{id}", agents.Patch)
	mux.HandleFunc("DELETE /api/v1/agents/{id}", agents.Delete)
	mux.HandleFunc("GET /api/v1/gateway/providers", gway.List)
	registerReportRoutes(mux, deps)
	mux.HandleFunc("GET /api/v1/system/status", system.Get)
	mux.HandleFunc("POST /api/v1/system/breaker/reset", system.Reset)
	mux.HandleFunc("GET /api/v1/events/stream", stream.ServeHTTP)
	mux.HandleFunc("POST /v1/chat/completions", chat.Complete)
	mux.HandleFunc("POST /api/v1/preferences", preferences.Save)

	// B-001: discovery endpoints. The mux previously only served
	// /api/v1/*, so the daemon root and the conventional /health and /docs
	// paths all returned the mux 404. A headless daemon still needs a
	// landing page and a health check.
	mux.HandleFunc("GET /{$}", handleLanding)
	mux.HandleFunc("GET /health", handleHealth)
	mux.HandleFunc("GET /docs", handleDocs)
	if deps.MCPHandler != nil {
		mux.Handle("/mcp", deps.MCPHandler)
	}
	return requestLoggingMiddleware(corsMiddleware(deps.UIOrigin, guardMiddleware(guardConfig{allowedHosts: deps.AllowedHosts, uiOrigin: deps.UIOrigin}, mux)))
}

// registerTaskEventRoutes serves the event log and the timeline replay (T-061) from one handler, which picks by path.
func registerTaskEventRoutes(mux *http.ServeMux, tasks controllers.TaskHandler) {
	for _, suffix := range []string{"events", "timeline"} {
		mux.HandleFunc("GET /api/v1/tasks/{id}/"+suffix, tasks.ListEvents)
	}
}

// handleLanding serves a minimal daemon landing page so GET / identifies the
// service and points at the API instead of returning the mux 404.
func handleLanding(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"service":"agentd","status":"ok","health":"/health","docs":"/docs","api":"/api/v1"}` + "\n"))
}

// handleHealth is the lightweight liveness probe (no store access).
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

// handleDocs serves a minimal human-readable endpoint catalog. It is a
// static overview, not full OpenAPI/Swagger — enough to explore the daemon
// without grepping the source.
func handleDocs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>agentd API</title></head>
<body>
<h1>agentd API</h1>
<p>Health: <a href="/health">/health</a> &middot; JSON API under <code>/api/v1</code> &middot; OpenAI-compatible chat at <code>POST /v1/chat/completions</code></p>
<ul>
<li>GET /api/v1/projects, GET /api/v1/projects/{id}, GET /api/v1/projects/{id}/tasks</li>
<li>POST /api/v1/projects/materialize, POST /api/v1/projects/{id}/workspace/ready</li>
<li>GET/POST /api/v1/tasks/{id}/comments, GET /api/v1/tasks/{id}/events, GET /api/v1/tasks/{id}/timeline, PATCH /api/v1/tasks/{id}</li>
<li>POST /api/v1/tasks/{id}/assign, /split, /retry, /human-resolution</li>
<li>GET /api/v1/agents, POST /api/v1/agents, GET/PATCH/DELETE /api/v1/agents/{id}, GET /api/v1/gateway/providers</li>
<li>GET /api/v1/reports/ai-usage</li>
<li>GET /api/v1/reports/tool-use</li>
<li>GET /api/v1/system/status, POST /api/v1/system/breaker/reset</li>
<li>GET /api/v1/events/stream (SSE), POST /api/v1/preferences</li>
</ul>
</body>
</html>
`))
}

// corsMiddleware adds CORS headers for the configured web UI origin
// (api.ui_origin, default http://localhost:3000) so the Next.js app can reach
// the daemon on another port without a proxy. Other origins receive no CORS
// headers, so arbitrary websites cannot read API responses in the browser.
func corsMiddleware(uiOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		trusted := isUIOrigin(origin, uiOrigin)
		if trusted {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Agentd-Materialize-Token")
		}
		if r.Method == http.MethodOptions && trusted {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requestLoggingMiddleware stamps every response with a fresh X-Request-ID (never
// taken from the client) so a logged 500 can be matched to what the caller saw,
// and logs HTTP requests at Debug level (only visible with -v/verbose mode).
// This provides visibility into endpoint access patterns without cluttering Info-level logs.
func requestLoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := uuid.NewString()
		w.Header().Set(httpx.HeaderRequestID, id)
		slog.Debug("http request", "request_id", id, "method", r.Method, "path", r.URL.Path, "remote_addr", r.RemoteAddr)
		next.ServeHTTP(w, r)
	})
}

func newTaskHandler(deps ServerDeps) controllers.TaskHandler {
	return controllers.TaskHandler{
		Store: deps.Store, Tasks: resolveTaskService(deps),
		MaterializeToken: deps.MaterializeToken,
		HumanResolver:    resolveHumanHandoffResolver(deps.Store),
		Scrubber:         deps.Scrubber,
	}
}

func resolveHumanHandoffResolver(store models.KanbanStore) models.HumanHandoffResolver {
	resolver, ok := any(store).(models.HumanHandoffResolver)
	if !ok {
		return nil
	}
	return resolver
}

func resolveAgentService(deps ServerDeps) *services.AgentService {
	if deps.Agents != nil {
		return deps.Agents
	}
	if deps.Store == nil {
		return nil
	}
	var bridge services.AgentBus
	if deps.Bus != nil {
		bridge = bus.AgentBridge{Bus: deps.Bus}
	}
	svc := services.NewAgentService(deps.Store, bridge)
	if lister, ok := deps.Gateway.(services.ProviderLister); ok {
		svc.Lister = lister
	}
	return svc
}

func resolveTaskService(deps ServerDeps) *services.TaskService {
	svc := deps.Tasks
	if svc == nil {
		if deps.Store == nil {
			return nil
		}
		board, _ := any(deps.Store).(models.KanbanBoardContract)
		svc = services.NewTaskService(deps.Store, board)
	}
	if deps.Bus != nil && svc != nil {
		svc = svc.WithBus(bus.TaskBridge{Bus: deps.Bus})
	}
	return svc
}

// registerReportRoutes mounts the read-only report endpoints.
func registerReportRoutes(mux *http.ServeMux, deps ServerDeps) {
	usage := resolveAIUsageService(deps)
	reports := controllers.ReportsHandler{AIUsage: usage}
	mux.HandleFunc("GET /api/v1/reports/ai-usage", reports.AIUsageReport)
	mux.HandleFunc("GET /api/v1/reports/tool-use", reports.ToolUseReport)
}

func resolveAIUsageService(deps ServerDeps) *services.AIUsageService {
	if deps.AIUsage != nil {
		return deps.AIUsage
	}
	if source, ok := any(deps.Store).(services.AIUsageSource); ok {
		return services.NewAIUsageService(source, nil)
	}
	return nil
}

func resolveSystemService(deps ServerDeps) *services.SystemService {
	if deps.System != nil {
		return deps.System
	}
	if deps.Summarizer == nil {
		return nil
	}
	return services.NewSystemService(deps.Summarizer, nil)
}

// toProviderEntries converts full ProviderConfig slices (which carry API keys
// and base URLs) into the minimal wire-safe summary used by GatewayHandler.
// Stripping credentials here ensures they never reside inside an HTTP handler.
func toProviderEntries(cfgs []spec.ProviderConfig) []controllers.ProviderEntry {
	entries := make([]controllers.ProviderEntry, 0, len(cfgs))
	for _, cfg := range cfgs {
		models := make([]string, 0, 1)
		if cfg.Model != "" {
			models = append(models, cfg.Model)
		}
		entries = append(entries, controllers.ProviderEntry{
			Name:    cfg.Name,
			Adapter: cfg.Adapter,
			Models:  models,
		})
	}
	return entries
}
