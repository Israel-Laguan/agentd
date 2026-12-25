"use client";

import { useState, useRef, useCallback } from "react";
import {
  ChatMessage,
  ChatResponse,
  ChatScopeOption,
  ChatStatusReport,
  DraftPlan,
  MaterializeResult,
} from "@/lib/types";
import { sendChat, postApprovePlan } from "@/lib/api";
import type { ChatSettings } from "@/lib/chat-settings";

function createMessageId() {
  return globalThis.crypto?.randomUUID?.() ?? `msg-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export function useChatSession(
  chatSettings: ChatSettings,
  setMessages: React.Dispatch<React.SetStateAction<ChatMessage[]>>,
  draftPlan: DraftPlan | null,
  setDraftPlan: React.Dispatch<React.SetStateAction<DraftPlan | null>>,
  setActiveTab: (tab: string) => void,
  onMaterialized?: (result: MaterializeResult) => void | Promise<void>,
  intakeRef?: React.RefObject<number>
) {
  const [pendingScopeOptions, setPendingScopeOptions] = useState<ChatScopeOption[]>([]);
  const [showIntentActions, setShowIntentActions] = useState(false);
  const [statusReport, setStatusReport] = useState<ChatStatusReport | null>(null);
  const [approving, setApproving] = useState(false);
  const approvingRef = useRef(false);
  const lastUserMessageRef = useRef<string>("");

  const clearStructuredUi = useCallback(() => {
    setPendingScopeOptions([]);
    setShowIntentActions(false);
    setStatusReport(null);
  }, []);

  const applyChatResponse = useCallback(
    (data: ChatResponse) => {
      if (data.plan) {
        setDraftPlan(data.plan);
        setStatusReport(null);
        setPendingScopeOptions([]);
        setShowIntentActions(false);
        return;
      }
      setDraftPlan(null);
      if (data.statusReport) {
        setStatusReport(data.statusReport);
        setPendingScopeOptions([]);
        setShowIntentActions(false);
        return;
      }
      setStatusReport(null);
      if (data.scopeClarification?.scopes.length) {
        setPendingScopeOptions(data.scopeClarification.scopes);
        setShowIntentActions(false);
        return;
      }
      setPendingScopeOptions([]);
      setShowIntentActions(Boolean(data.intentClarification));
    },
    [setDraftPlan]
  );

  const assistantFromResponse = (data: ChatResponse): ChatMessage =>
    data?.message
      ? { ...data.message, id: data.message.id || createMessageId() } as ChatMessage
      : {
          id: createMessageId(),
          role: "assistant",
          content: "Sorry, I couldn't get a response — please try again.",
        };

  const runChat = async (message: string, setIsTyping: (v: boolean) => void, scope?: ChatScopeOption) => {
    const intake = intakeRef?.current;
    const left = () => intakeRef?.current !== intake; // NEW INTAKE was pressed: the reply belongs to no chat
    setIsTyping(true);
    clearStructuredUi();
    try {
      const data = await sendChat(message, chatSettings, scope && [scope.id], scope?.label);
      if (left()) return;
      const assistant = assistantFromResponse(data);
      setMessages((p) => [...p, assistant]);
      applyChatResponse(data);
    } catch (error) {
      console.error("Failed to send message:", error);
      if (left()) return;
      setMessages((p) => [
        ...p,
        {
          id: createMessageId(),
          role: "assistant",
          content: "Sorry, I encountered an error processing your request. Please try again.",
        },
      ]);
    } finally {
      if (!left()) setIsTyping(false);
    }
  };

  const handleSend = async (input: string, setInput: (v: string) => void, setIsTyping: (v: boolean) => void) => {
    if (!input.trim()) return;

    const userMsg = { id: createMessageId(), role: "user", content: input } as ChatMessage;
    lastUserMessageRef.current = input;

    setMessages((p) => [...p, userMsg]);
    setInput("");
    await runChat(input, setIsTyping);
  };

  const handleScopeSelect = async (scope: ChatScopeOption, setIsTyping: (v: boolean) => void) => {
    setPendingScopeOptions([]);
    const originalMessage = lastUserMessageRef.current;
    if (!originalMessage) return;

    const userMsg = {
      id: createMessageId(),
      role: "user" as const,
      content: `[Scope selected: ${scope.id}]`,
    };
    setMessages((p) => [...p, userMsg]);
    await runChat(originalMessage, setIsTyping, scope);
  };

  const sendSuggested = async (text: string, setIsTyping: (v: boolean) => void) => {
    lastUserMessageRef.current = text;
    const userMsg = { id: createMessageId(), role: "user" as const, content: text };
    setMessages((p) => [...p, userMsg]);
    await runChat(text, setIsTyping);
  };

  // The ref, not the state, guards re-entry: a double click lands before React
  // re-renders the disabled button, and each POST materializes a new project.
  const approvePlan = async () => {
    if (!draftPlan || approvingRef.current) return;
    approvingRef.current = true;
    setApproving(true);
    let result: MaterializeResult;
    try {
      result = await postApprovePlan(draftPlan);
    } catch (e) {
      approvingRef.current = false;
      setApproving(false);
      console.error(e);
      setMessages((p) => [
        ...p,
        {
          id: createMessageId(),
          role: "assistant",
          content: "Failed to materialize the plan. Check the daemon logs and try again.",
        },
      ]);
      return;
    }
    approvingRef.current = false;
    setApproving(false);
    setDraftPlan(null);
    clearStructuredUi();
    setMessages((p) => [
      ...p,
      {
        id: createMessageId(),
        role: "assistant",
        content: "The workforce has been deployed. You can track progress on the board.",
      },
    ]);
    try {
      await onMaterialized?.(result);
    } catch (e) {
      console.error("onMaterialized callback error:", e);
    }
    setActiveTab("board");
  };

  return {
    pendingScopeOptions,
    showIntentActions,
    statusReport,
    clearStructuredUi,
    handleSend,
    handleScopeSelect,
    sendSuggested,
    approvePlan,
    approving,
  };
}
