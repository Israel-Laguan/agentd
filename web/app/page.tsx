"use client";

import { useState, useEffect, useRef, useCallback } from "react";
import { LayoutDashboard } from 'lucide-react';
import { AnimatePresence } from "framer-motion";
import {
  Task,
  ChatMessage,
  DraftPlan,
} from '@/lib/types';
import { fetchProviders, resolveHumanHandoff } from "@/lib/api";
import { USE_MOCK } from "@/lib/api-config";
import { BoardView } from "@/app/components/board/board-view";
import { BoardNotices } from "@/app/components/board/board-notices";
import { ChatView } from "@/app/components/chat/chat-view";
import { LogsView } from "@/app/components/logs-view";
import { Footer } from "@/app/components/layout/footer";
import { Header } from "@/app/components/layout/header";
import { Sidebar } from "./components/layout/sidebar";
import { TaskDrawer } from "@/app/components/task/task-drawer";
import type { ChatSettings } from "@/lib/chat-settings";
import { useDashboard } from "@/app/hooks/use-dashboard";
import { useBoardStream } from "@/app/hooks/use-board-stream";
import { useTaskBoard } from "@/app/hooks/use-task-board";

const DEFAULT_CHAT_SETTINGS: ChatSettings = {
  provider: "openai",
  model: "gpt-4o",
  effort: "medium",
};

export default function Page() {
  const [activeTab, setActiveTab] = useState('chat');
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [draftPlan, setDraftPlan] = useState<DraftPlan | null>(null);
  const [selectedTask, setSelectedTask] = useState<Task | null>(null);
  const [taskEventRefreshKey, setTaskEventRefreshKey] = useState(0);
  const [input, setInput] = useState("");
  const [isTyping, setIsTyping] = useState(false);
  const [chatSettings, setChatSettings] = useState<ChatSettings>(DEFAULT_CHAT_SETTINGS);
  const inputRef = useRef<HTMLInputElement>(null);
  const intakeRef = useRef(0);

  const {
    workforce,
    localTasks,
    setLocalTasks,
    boardError,
    boardIssues,
    daemonState,
    systemStatus,
    handleMaterialized,
    refreshDashboard,
    refreshProject,
  } = useDashboard(setSelectedTask);

  const { taskActivityKey, commentActivityKey } = useBoardStream({
    selectedTaskId: selectedTask?.id,
    refreshProject: (projectId) => void refreshProject(projectId),
    resync: () => void refreshDashboard(false).catch(() => {}),
  });

  const { handleDragEnd, handleUpdateTask, writeError, clearWriteError } = useTaskBoard(
    localTasks,
    setLocalTasks,
    setSelectedTask
  );

  useEffect(() => {
    fetchProviders().then((list) => {
      const first = list[0];
      setChatSettings(prev =>
        (prev.provider !== DEFAULT_CHAT_SETTINGS.provider || prev.model !== DEFAULT_CHAT_SETTINGS.model)
          ? prev
          : first
            ? { ...prev, provider: first.name, model: first.models[0] ?? "" }
            : prev
      );
    }).catch(() => {
      // Daemon unreachable in USE_MOCK=false; keep existing defaults silently.
    });
  }, []);

  const handleNewIntake = useCallback(() => {
    intakeRef.current++;
    setIsTyping(false);
    setActiveTab('chat');
    setMessages([]);
    setDraftPlan(null);
    setInput('');
    setSelectedTask(null);
    setChatSettings(prev => ({ provider: prev.provider, model: prev.model, effort: "medium" }));
    requestAnimationFrame(() => inputRef.current?.focus());
  }, []);

  const onMaterialized = useCallback(
    (result: Parameters<typeof handleMaterialized>[0]) =>
      handleMaterialized(result, setSelectedTask),
    [handleMaterialized]
  );

  const handleOpenTask = useCallback(
    async (taskId: string) => {
      try {
        setActiveTab('board');
        let task = localTasks.find((candidate) => candidate.id === taskId);
        if (!task) {
          const tasks = await refreshDashboard(false);
          task = tasks.find((candidate) => candidate.id === taskId);
        }
        if (task) setSelectedTask(task);
      } catch (error) {
        console.error("Failed to open task", error);
      }
    },
    [localTasks, refreshDashboard]
  );

  const handleResolveHandoff = async (
    taskId: string,
    result: string,
    expectedUpdatedAt: number | string
  ) => {
    const resolution = await resolveHumanHandoff(taskId, result, expectedUpdatedAt);
    setLocalTasks((tasks) => {
      const updated = tasks.map((task) => {
        if (task.id === resolution.task.id) return resolution.task;
        if (task.id === resolution.parent.id) return resolution.parent;
        return task;
      });
      const ids = new Set(updated.map((task) => task.id));
      if (!ids.has(resolution.task.id)) updated.push(resolution.task);
      if (!ids.has(resolution.parent.id)) updated.push(resolution.parent);
      return updated;
    });
    setSelectedTask(resolution.task);
    setTaskEventRefreshKey((value) => value + 1);
  };

  const onUpdateTask = async (id: string, patch: Partial<Task>) => {
    try {
      await handleUpdateTask(id, patch);
    } catch (err) {
      console.error("Failed to update task", err);
      throw err;
    }
  };

  return (
    <div className="flex h-screen bg-bg font-sans text-text selection:bg-blue selection:text-bg">
      <Sidebar 
        activeTab={activeTab} 
        setActiveTab={setActiveTab} 
        workforce={workforce} 
      />

      <main className="flex-1 flex flex-col overflow-hidden relative">
        <Header daemon={daemonState} mock={USE_MOCK} status={systemStatus} onStartNewIntake={handleNewIntake} />

        <div className="flex-1 overflow-y-auto p-6 md:p-8">
          <AnimatePresence mode="wait">
            {activeTab === 'chat' && (
              <ChatView
                messages={messages}
                setMessages={setMessages}
                draftPlan={draftPlan}
                setDraftPlan={setDraftPlan}
                setActiveTab={setActiveTab}
                onMaterialized={onMaterialized}
                onOpenTask={(taskId) => void handleOpenTask(taskId)}
                input={input}
                setInput={setInput}
                isTyping={isTyping}
                setIsTyping={setIsTyping}
                inputRef={inputRef}
                intakeRef={intakeRef}
                chatSettings={chatSettings}
                setChatSettings={setChatSettings}
              />
            )}

            {activeTab === 'board' && (
              <>
                <BoardNotices unreachable={boardError} issues={boardIssues} />
                {writeError && (
                  <div
                    role="alert"
                    className="mx-4 mt-3 px-3 py-2 rounded-md bg-red-500/10 border border-red-500/30 text-red-400 text-xs flex items-center justify-between gap-3"
                  >
                    <span>{writeError}</span>
                    <button type="button" onClick={clearWriteError} aria-label="Dismiss error">
                      &times;
                    </button>
                  </div>
                )}
                <BoardView
                  tasks={localTasks}
                  onDragEnd={handleDragEnd}
                  onTaskClick={setSelectedTask}
                />
              </>
            )}

            {activeTab === 'logs' && (
              <LogsView tasks={localTasks} />
            )}

            {(activeTab === 'workforce' || activeTab === 'knowledge' || activeTab === 'settings') && (
              <div className="flex flex-col items-center justify-center h-full text-center py-20">
                <LayoutDashboard size={40} className="text-border mb-6" />
                <h2 className="text-xl font-bold text-text uppercase tracking-tight mb-2">{activeTab} Module</h2>
                <p className="text-text-dim text-xs max-w-sm">Access Restricted: User profile lacks clearance for this sector in the v1.x core kernel.</p>
              </div>
            )}
          </AnimatePresence>
        </div>
      </main>

      <Footer
        daemonReachable={!boardError}
        breakerState={systemStatus?.breaker?.state}
        totalTokens={systemStatus?.total_token_usage ?? null}
        runningTasks={
          systemStatus?.status?.summary.tasks_by_state?.RUNNING ?? null
        }
        rollingBudget={
          systemStatus?.rolling_budget_enabled &&
          systemStatus.rolling_token_limit &&
          systemStatus.rolling_token_remaining !== undefined
            ? {
                limit: systemStatus.rolling_token_limit,
                remaining: systemStatus.rolling_token_remaining,
              }
            : null
        }
      />
      <TaskDrawer
        task={selectedTask}
        onClose={() => setSelectedTask(null)}
        onUpdateTask={onUpdateTask}
        onResolveHandoff={handleResolveHandoff}
        eventRefreshKey={taskEventRefreshKey + taskActivityKey}
        commentRefreshKey={commentActivityKey}
      />
    </div>
  );
}
