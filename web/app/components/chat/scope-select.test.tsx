import { expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import type { ChatMessage, ChatResponse } from "@/lib/types";
import { ChatView } from "./chat-view";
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

// B-141: the buttons of the old intake sent its message into the new one.
it("drops the last reply's panels when a new intake empties the chat", async () => {
  function Page() {
    const [messages, setMessages] = useState<ChatMessage[]>([]);
    return (
      <>
        <button onClick={() => setMessages([])}>new intake</button>
        <ChatView
          messages={messages} setMessages={setMessages} draftPlan={null} setDraftPlan={noop} setActiveTab={noop}
          input="Build auth and payments" setInput={noop} isTyping={false} setIsTyping={noop}
          chatSettings={settings} setChatSettings={noop}
        />
      </>
    );
  }
  sendChat.mockResolvedValueOnce({
    message: { id: "r", role: "assistant", content: "" },
    scopeClarification: { message: "", scopes: [{ id: "scope-2", label: "Payments" }] },
  });
  render(<Page />);

  fireEvent.keyDown(screen.getByRole("textbox"), { key: "Enter" });
  await screen.findByText("Payments");
  fireEvent.click(screen.getByText("new intake"));

  expect(screen.queryByText("Payments")).toBeNull();
});
