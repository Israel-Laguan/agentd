"use client";

import { useState } from "react";
import { motion } from "framer-motion";
import {
  ChatMessage,
  DraftPlan,
  MaterializeResult,
} from "@/lib/types";

import { ChatMessageView } from "./chat-message";
import { ChatInput } from "./chat-input";
import { DraftPlanView } from "./draft-plan-view";
import { ChatTyping } from "./chat-typing";
import { ChatEmptyState } from "./chat-empty-state";
import { ChatStatusReportView } from "./chat-status-report-view";
import {
  ChatScopeClarificationPanel,
  ChatIntentClarificationPanel,
} from "./chat-clarification-panel";
import { Settings } from "lucide-react";
import { ChatSettingsModal } from "./chat-settings-modal";
import type { ChatSettings } from "@/lib/chat-settings";
import { useChatSession } from "./use-chat-session";

interface ChatViewProps {
  messages: ChatMessage[];
  setMessages: React.Dispatch<React.SetStateAction<ChatMessage[]>>;
  draftPlan: DraftPlan | null;
  setDraftPlan: React.Dispatch<React.SetStateAction<DraftPlan | null>>;
  setActiveTab: (tab: string) => void;
  onMaterialized?: (result: MaterializeResult) => void | Promise<void>;
  onOpenTask?: (taskId: string) => void;
  input: string;
  setInput: (v: string) => void;
  isTyping: boolean;
  setIsTyping: (v: boolean) => void;
  inputRef?: React.RefObject<HTMLInputElement | null>;
  /** Counts NEW INTAKE presses; a reply to an earlier intake is dropped. */
  intakeRef?: React.RefObject<number>;
  chatSettings: ChatSettings;
  setChatSettings: React.Dispatch<React.SetStateAction<ChatSettings>>;
}

export function ChatView({
  messages,
  setMessages,
  draftPlan,
  setDraftPlan,
  setActiveTab,
  onMaterialized,
  onOpenTask,
  input,
  setInput,
  isTyping,
  setIsTyping,
  inputRef,
  intakeRef,
  chatSettings,
  setChatSettings
}: ChatViewProps) {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [draftSettings, setDraftSettings] = useState(chatSettings);

  const {
    pendingScopeOptions,
    showIntentActions,
    statusReport,
    handleSend,
    handleScopeSelect,
    sendSuggested,
    approvePlan,
    approving,
  } = useChatSession(
    chatSettings,
    setMessages,
    draftPlan,
    setDraftPlan,
    setActiveTab,
    onMaterialized,
    intakeRef
  );

  // NEW INTAKE empties the messages, but the session keeps the last reply's panels (B-141).
  const started = messages.length > 0;

  return (
    <motion.div
        key="chat"
        initial={{ opacity: 0, scale: 0.99 }}
        animate={{ opacity: 1, scale: 1 }}
        exit={{ opacity: 0, scale: 0.99 }}
        className="max-w-4xl mx-auto h-full flex flex-col"
    > 
      <div className="flex justify-end items-center gap-2">
        <span>Chat Settings</span>
        <button
          type="button"
          aria-label="Open chat settings"
          onClick={() => {
            setDraftSettings(chatSettings);
            setSettingsOpen(true);
          }}
          className="p-2 text-text-dim hover:text-text hover:border-text-dim transition-all"
        >
          <Settings size={20} />
        </button>

      </div>
      
      <div className="flex-1 space-y-6 mb-8 overflow-y-auto pb-4 px-2">
        {messages.length === 0 && (
          <ChatEmptyState setInput={setInput} />
        )}

        {messages.map((m, i) => (
          <ChatMessageView key={m.id ?? i} message={m} />
        ))}

        {isTyping && <ChatTyping />}

        {started && statusReport && (
          <ChatStatusReportView report={statusReport} onOpenTask={onOpenTask} />
        )}

        {started && pendingScopeOptions.length > 0 && (
          <ChatScopeClarificationPanel
            scopes={pendingScopeOptions}
            onSelect={(scope) => void handleScopeSelect(scope, setIsTyping)}
          />
        )}

        {started && showIntentActions && (
          <ChatIntentClarificationPanel
            onStatusCheck={() => void sendSuggested("What's the status of my projects?", setIsTyping)}
            onPlanWork={() => void sendSuggested("I'd like to plan new work for my project", setIsTyping)}
          />
        )}

        {draftPlan && (
          <DraftPlanView
            plan={draftPlan}
            approving={approving}
            onApprove={approvePlan}
            onReplan={() => setDraftPlan(null)}
          />
        )}
      </div>

      <ChatInput
        value={input}
        setValue={setInput}
        onSend={() => void handleSend(input, setInput, setIsTyping)}
        isTyping={isTyping}
        inputRef={inputRef}
      />

      <ChatSettingsModal
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        settings={draftSettings}
        setSettings={setDraftSettings}
        onSave={setChatSettings}
      />
    </motion.div>
  );
}
