package acp

import (
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
)

type toolCall struct {
	kind     acpsdk.ToolKind
	status   acpsdk.ToolCallStatus
	title    string
	rawInput any
}

// callStartWait bounds how long a permission request for a call agentd has
// not seen yet waits for the call's start: the SDK handles a request on its
// own goroutine while notifications are applied in order, so the start the
// agent sent first may still be queued.
const callStartWait = 2 * time.Second

// recordedCall is what ACP last recorded for a tool call. A later
// request_permission may omit the kind, title or input, so the driver falls
// back to these before checking the call. With wait, a call not seen yet is
// waited for up to callStartWait; ok is false when it never arrived.
func (s *session) recordedCall(id acpsdk.ToolCallId, wait bool) (toolCall, bool) {
	timer := time.NewTimer(callStartWait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		call, ok := s.calls[id]
		if s.noted == nil {
			s.noted = make(chan struct{})
		}
		noted := s.noted
		s.mu.Unlock()
		if ok || !wait {
			return call, ok
		}
		select {
		case <-noted:
		case <-timer.C:
			return toolCall{}, false
		case <-s.ctx.Done():
			return toolCall{}, false
		}
	}
}

// noteToolCall records a tool call's latest kind and status. ACP lets either
// change in a later update, so a call counts as evidence only when both its
// latest values qualify.
func (s *session) noteToolCall(id acpsdk.ToolCallId, kind *acpsdk.ToolKind, status *acpsdk.ToolCallStatus, title *string, rawInput any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call, known := s.calls[id]
	// Another call after the refused one failed: the agent carried on (B-117).
	// While it has not failed, opencode is only finishing the calls of the same
	// answer, and then ends the turn on the refusal.
	if !known && s.calls[s.refusedCall].status == acpsdk.ToolCallStatusFailed {
		s.refused = ""
	}
	if kind != nil && *kind != "" {
		call.kind = *kind
	}
	if status != nil {
		call.status = *status
	}
	if title != nil && *title != "" {
		call.title = *title
	}
	if rawInput != nil {
		call.rawInput = rawInput
	}
	s.calls[id] = call
	if s.noted != nil {
		close(s.noted)
		s.noted = nil
	}
}

// correctKind makes cline's apply_patch an edit: cline offers it in place of its
// editor to a GPT or Codex model, and reports it as kind other (B-139). A
// command stays one, whatever its title: the command policy must see it.
func correctKind(kind *acpsdk.ToolKind, title *string) {
	if kind != nil && *kind != acpsdk.ToolKindExecute && isPatch(title) {
		*kind = acpsdk.ToolKindEdit
	}
}

// correctStatus marks a call failed when its output says so: cline reports an
// edit it could not make as completed, with success false.
func correctStatus(status *acpsdk.ToolCallStatus, output any) {
	out, ok := output.(map[string]any)
	if ok && out["success"] == false && status != nil && *status == acpsdk.ToolCallStatusCompleted {
		*status = acpsdk.ToolCallStatusFailed
	}
}

// mergeRecorded fills what a permission request omitted from the call's
// start: the kind, the title and the input the hooks check. Only a request
// without a kind waits for the start; with one, the call can be checked as
// sent. An explicit kind replaces the recorded one, so a later request that
// omits it sees the latest.
func (s *session) mergeRecorded(tc *acpsdk.ToolCallUpdate) {
	explicitKind := tc.Kind != nil && *tc.Kind != ""
	if explicitKind {
		defer s.noteToolCall(tc.ToolCallId, tc.Kind, nil, nil, nil)
	}
	defer func() { correctKind(tc.Kind, tc.Title) }() // before the note above, with the title filled in
	noTitle := tc.Title == nil || *tc.Title == ""
	if explicitKind && tc.RawInput != nil && !noTitle {
		return
	}
	call, ok := s.recordedCall(tc.ToolCallId, !explicitKind)
	if !ok {
		return
	}
	if !explicitKind && call.kind != "" {
		tc.Kind = &call.kind
	}
	if tc.RawInput == nil {
		tc.RawInput = call.rawInput
	}
	if noTitle && call.title != "" {
		tc.Title = &call.title
	}
}
