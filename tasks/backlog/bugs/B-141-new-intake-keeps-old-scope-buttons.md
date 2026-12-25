# B-141: NEW INTAKE keeps the last reply's buttons

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by the review of S24 PR 03) |
| Severity | minor |
| Links | `web/app/components/chat/chat-view.tsx` |

## Symptoms

After NEW INTAKE, the scope buttons of the old conversation are still there. A click sends the old message into the new intake.

## Actual

NEW INTAKE empties the messages, but the panels are state of `useChatSession`, which it does not reset. The status report and the intent buttons stay for the same reason.

## Resolution

Done on `feat/s24-pr03`. The three panels show only when the chat has messages. Sending a message already clears them, so they do not come back.

**Left open:** a reply that is still on its way when NEW INTAKE is pressed arrives in the new intake.
