// Package controllers wires HTTP handlers to service-layer logic. The chat
// handler exposes an OpenAI-compatible POST /v1/chat/completions endpoint
// that routes the last user message through Frontdesk before planning.
//
// Wire compatibility is asserted by round-tripping our emitted JSON through
// github.com/openai/openai-go/v3 response types in tests; see the related
// chat tests under internal/api.
package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentd/agentkit/correlation"
	"agentd/internal/api/httpx"
	"agentd/internal/frontdesk"
	"agentd/internal/gateway"
	"agentd/internal/memory"
	"agentd/internal/models"
)

// ChatHandler implements the OpenAI-compatible chat completions endpoint.
type ChatHandler struct {
	Planner   *frontdesk.Planner
	Retriever *memory.Retriever
}

// chatRequest mirrors the OpenAI Chat Completions wire shape with
// agentd extensions (approved_scopes, approved_scope_label, files). We decode into our own struct
// rather than openai.ChatCompletionNewParams because the SDK's request
// types use param.Opt[T] / OfX union fields with omitzero semantics and do
// not unmarshal cleanly from arbitrary JSON.
type chatRequest struct {
	Model       string                  `json:"model"`
	Messages    []gateway.PromptMessage `json:"messages"`
	MaxTokens   int                     `json:"max_tokens,omitempty"`
	Stream      bool                    `json:"stream,omitempty"`
	Temperature float64                 `json:"temperature,omitempty"`
	// Tools and ToolChoice are accepted for OpenAI wire compat but not
	// validated; presence enables tool_calls in the response (see
	// includeToolCalls below).
	Tools      []json.RawMessage `json:"tools,omitempty"`
	ToolChoice json.RawMessage   `json:"tool_choice,omitempty"`
	// agentd extensions
	ApprovedScopes []string `json:"approved_scopes,omitempty"`
	// ApprovedScopeLabel is the label the scope clarification gave the approved scope.
	ApprovedScopeLabel string     `json:"approved_scope_label,omitempty"`
	Files              []chatFile `json:"files,omitempty"`
}

type chatFile struct {
	Name    string `json:"name,omitempty"`
	Path    string `json:"path,omitempty"`
	Content string `json:"content,omitempty"`
}

// maxChatBody caps a chat request; it is larger than the default because
// attached files travel inline in the JSON.
const maxChatBody int64 = 4 << 20

// Complete handles POST /v1/chat/completions.
func (h ChatHandler) Complete(w http.ResponseWriter, r *http.Request) {
	corrID := uuid.NewString()
	ctx := correlation.WithID(r.Context(), corrID)
	log := correlation.Logger(ctx)
	log.DebugContext(ctx, "chat intake: request received")
	req, rawMessage, ok := parseChatRequest(w, r, ctx, log)
	if !ok {
		log.DebugContext(ctx, "chat intake: request rejected", "error", "invalid_request")
		return
	}
	log.DebugContext(ctx, "chat intake: parsed request",
		"flow", selectedFlow(req), "message_count", len(req.Messages),
		"stream", req.Stream, "model", req.Model, "has_tools", len(req.Tools) > 0,
	)
	intent, files, err := frontdesk.PrepareIntent(h.Planner.Stash, rawMessage, convertFiles(req.Files))
	if err != nil {
		log.WarnContext(ctx, "chat intake: intent preparation failed", "error", err)
		httpx.WriteMappedError(w, err)
		return
	}
	var projectID string
	if len(req.ApprovedScopes) == 1 {
		projectID = req.ApprovedScopes[0]
	}
	userID := r.Header.Get("X-Agentd-User")
	intent = h.prependRecalledContext(ctx, intent, projectID, userID)
	log.DebugContext(ctx, "chat intake: routing to planner",
		"approved_scopes", len(req.ApprovedScopes), "project_id", projectID, "has_files", len(files) > 0,
	)
	if req.Stream {
		h.completeStreaming(w, r, req, intent, files, ctx, log)
		return
	}
	content, err := h.Planner.PlanContent(ctx, req.scopes(), intent, files)
	log.DebugContext(ctx, "chat intake: request completed",
		"result", requestOutcome(err, content), "content_length", len(content),
	)
	if err != nil {
		writePlannerError(ctx, log, w, req.Model, err)
		return
	}
	toolCalls, finishReason := buildToolCalls(content, req.Tools, req.ToolChoice)
	httpx.WriteJSON(w, http.StatusOK, completion(req.Model, string(content), toolCalls, finishReason))
}

// writePlannerError maps a non-streaming planner failure to its HTTP reply.
func writePlannerError(ctx context.Context, log *slog.Logger, w http.ResponseWriter, model string, err error) {
	switch {
	case approvedScopeMessage(err) != "":
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, approvedScopeMessage(err))
	case isAICoreTimeout(err):
		log.WarnContext(ctx, "chat intake: LLM timeout", "error", err)
		httpx.WriteJSON(w, http.StatusOK, completion(model, systemTimeoutMessage, nil, finishReasonStop))
	case errors.Is(err, models.ErrInvalidJSONResponse):
		log.WarnContext(ctx, "chat intake: planner failed", "error", err)
		message := err.Error()
		if validation, _, ok := strings.Cut(message, "; raw response:"); ok {
			message = validation
		}
		httpx.WriteError(w, http.StatusUnprocessableEntity, httpx.CodeValidation, "planner returned an invalid plan: "+strings.TrimSpace(message))
	default:
		log.WarnContext(ctx, "chat intake: planner failed", "error", err)
		httpx.WriteMappedError(w, err)
	}
}

func parseChatRequest(w http.ResponseWriter, r *http.Request, ctx context.Context, log *slog.Logger) (chatRequest, string, bool) {
	httpx.LimitBody(w, r, maxChatBody)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		log.WarnContext(ctx, "chat intake: failed to read request body", "error", err)
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "could not read request body")
		return chatRequest{}, "", false
	}
	var req chatRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		log.WarnContext(ctx, "chat intake: invalid JSON body", "error", err)
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid JSON request body")
		return chatRequest{}, "", false
	}
	message := frontdesk.LastUserMessage(req.Messages)
	if message == "" {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "a user message is required")
		return chatRequest{}, "", false
	}
	return req, message, true
}

// streamErrorText logs a streaming planner failure with the request ID and
// returns the generic text the client sees in its place.
func streamErrorText(ctx context.Context, log *slog.Logger, w http.ResponseWriter, err error) string {
	id := w.Header().Get(httpx.HeaderRequestID)
	log.ErrorContext(ctx, "chat intake: streaming planner failed", "request_id", id, "error", err)
	return "error: " + httpx.MessageInternal
}

// completeStreaming emits the response as an SSE stream of chatChunk
// frames terminated by "data: [DONE]\n\n", matching OpenAI's stream:true
// wire format.
func (h ChatHandler) completeStreaming(
	w http.ResponseWriter,
	r *http.Request,
	req chatRequest,
	intent string,
	files []frontdesk.FileRef,
	ctx context.Context,
	log *slog.Logger,
) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		log.ErrorContext(ctx, "chat intake: streaming not supported")
		httpx.WriteError(w, http.StatusInternalServerError, httpx.CodeInternal, "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	id := "chatcmpl-" + uuid.NewString()
	model := req.Model
	if model == "" {
		model = "agentd"
	}

	writeFrame := func(delta chatChunkDelta, finish *string) {
		chunk := chatChunk{
			ID: id, Object: chatObjectChunk, Created: time.Now().Unix(), Model: model,
			Choices: []chatChunkChoice{{Index: 0, Delta: delta, FinishReason: finish}},
		}
		payload, err := json.Marshal(chunk)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		flusher.Flush()
	}

	writeFrame(chatChunkDelta{Role: "assistant"}, nil)

	finishStop := finishReasonStop
	content, err := h.Planner.PlanContent(ctx, req.scopes(), intent, files)
	outcome := requestOutcome(err, content)
	switch {
	case approvedScopeMessage(err) != "":
		writeFrame(chatChunkDelta{Content: approvedScopeMessage(err)}, &finishStop)
	case isAICoreTimeout(err):
		writeFrame(chatChunkDelta{Content: systemTimeoutMessage}, &finishStop)
	case err != nil:
		writeFrame(chatChunkDelta{Content: streamErrorText(ctx, log, w, err)}, &finishStop)
	default:
		toolCalls, finish := buildToolCalls(content, req.Tools, req.ToolChoice)
		f := finish
		writeFrame(chatChunkDelta{Content: string(content), ToolCalls: toolCalls}, &f)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	flusher.Flush()
	log.DebugContext(ctx, "chat intake: streaming request completed",
		"result", outcome, "content_length", len(content),
	)
}

func (h ChatHandler) prependRecalledContext(ctx context.Context, intent, projectID, userID string) string {
	if h.Retriever == nil {
		return intent
	}
	recalled := h.Retriever.Recall(ctx, intent, projectID, userID)
	if len(recalled) == 0 {
		return intent
	}
	lessons := memory.FormatLessons(recalled)
	prefs := memory.FormatPreferences(recalled)
	var prefix string
	if prefs != "" {
		prefix += prefs + "\n\n"
	}
	if lessons != "" {
		prefix += lessons + "\n\n"
	}
	if prefix == "" {
		return intent
	}
	return prefix + intent
}

func convertFiles(files []chatFile) []frontdesk.InputFile {
	if len(files) == 0 {
		return nil
	}
	out := make([]frontdesk.InputFile, len(files))
	for i, f := range files {
		out[i] = frontdesk.InputFile{Name: f.Name, Path: f.Path, Content: f.Content}
	}
	return out
}

func isAICoreTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, models.ErrLLMUnreachable)
}

// selectedFlow describes which intake processing path a request will take so
// the intake log can distinguish streaming vs agentic-tool vs plain chat turns
// without logging the full user content.
func selectedFlow(req chatRequest) string {
	if req.Stream {
		return "stream"
	}
	if len(req.Tools) > 0 {
		return "agentic"
	}
	return "chat"
}

// requestOutcome is the intake-level outcome used in the "request completed"
// log. It is computed before any error-handoff so the outcome is always
// recorded for the correlation trace.
func requestOutcome(err error, content []byte) string {
	if err != nil {
		return "error"
	}
	if len(content) == 0 {
		return "empty"
	}
	return "ok"
}
