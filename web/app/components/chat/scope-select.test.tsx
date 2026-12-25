import { expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ChatResponse } from "@/lib/types";
import { useChatSession } from "./use-chat-session";
import { ChatScopeClarificationPanel } from "./chat-clarification-panel";

const sendChat = vi.fn<(...args: unknown[]) => Promise<ChatResponse>>();

vi.mock("@/lib/api", () => ({
  sendChat: (...args: unknown[]) => sendChat(...args),
  postApprovePlan: vi.fn(),
}));

const settings = { provider: "", model: "", effort: "medium" } as const;
const noop = () => {};

function Harness() {
  const s = useChatSession(settings, noop, null, noop, noop);
  return (
    <>
      <button onClick={() => void s.handleSend("Build auth and payments", noop, noop)}>send</button>
      <ChatScopeClarificationPanel
        scopes={s.pendingScopeOptions}
        onSelect={(scope) => void s.handleScopeSelect(scope, noop)}
      />
    </>
  );
}

// Issue 170: the planner cannot tell what "scope-1" is without its label.
it("sends the chosen scope's label with its id", async () => {
  const message = { id: "m", role: "assistant" as const, content: "" };
  sendChat.mockResolvedValueOnce({
    message,
    scopeClarification: { message: "", scopes: [{ id: "scope-1", label: "Auth service" }, { id: "scope-2", label: "Payments" }] },
  });
  sendChat.mockResolvedValueOnce({ message });
  render(<Harness />);

  fireEvent.click(screen.getByText("send"));
  fireEvent.click(await screen.findByText("Auth service"));

  await waitFor(() => expect(sendChat).toHaveBeenCalledTimes(2));
  expect(sendChat.mock.calls[1]).toEqual(["Build auth and payments", settings, ["scope-1"], "Auth service"]);
});
