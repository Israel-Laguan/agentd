package acp

import (
	"context"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
)

// An explicit kind in a permission request replaces the recorded one, so a later
// request that omits it, and the evidence count, see the latest kind.
func TestExplicitPermissionKindReplacesTheRecordedOne(t *testing.T) {
	t.Parallel()
	c := &client{sessions: map[acpsdk.SessionId]*session{}}
	s := c.open(context.Background(), "s", Request{NoWorkspace: true})
	id := acpsdk.ToolCallId("c1")
	read, edit, done := acpsdk.ToolKindRead, acpsdk.ToolKindEdit, acpsdk.ToolCallStatusCompleted
	s.noteToolCall(id, &read, nil, nil, nil)
	if _, err := c.RequestPermission(context.Background(), acpsdk.RequestPermissionRequest{SessionId: "s", ToolCall: acpsdk.ToolCallUpdate{ToolCallId: id, Kind: &edit}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.recordedCall(id, false); got.kind != edit {
		t.Fatalf("recorded kind = %q; want %q", got.kind, edit)
	}
	s.noteToolCall(id, nil, &done, nil, nil)
	if n := s.evidence(); n != 1 {
		t.Fatalf("evidence = %d; want the completed edit counted", n)
	}
}
