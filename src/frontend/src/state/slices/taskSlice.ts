import type { StateCreator } from "zustand";
import { Agent, errMessage } from "../../api/services";
import type { ChatMsg, PlanStep, State } from "../storeTypes";
import { uid } from "../operations";

interface SessionTask {
  taskId: string;
  chat: ChatMsg[];
  chatDraft: string;
  agentPlan: PlanStep[];
  agentMode: boolean;
}

export interface TaskSlice {
  taskId: string;
  taskSwitching: boolean;
  pausedTasks: SessionTask[];
  selectTask: (id?: string) => Promise<void>;
}

const maxSessionTasks = 8;

export function hasConversation(state: State): boolean {
  return state.chat.length > 0 || state.pausedTasks.some((task) => task.chat.length > 0);
}

function captureTask({ taskId, chat, chatDraft, agentPlan, agentMode }: State): SessionTask {
  return { taskId, chat, chatDraft, agentPlan, agentMode };
}

export const createTaskSlice: StateCreator<State, [], [], TaskSlice> = (set, get) => ({
  taskId: "",
  taskSwitching: false,
  pausedTasks: [],

  selectTask: async (id) => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning || state.conversationResetting || state.taskSwitching ||
        state.chatStreaming || state.llmConfigSaving || state.clearChatReviewOpen) return;
    const keep = state.chat.length > 0 || !!state.chatDraft || state.agentPlan.length > 0;
    if (id === state.taskId || (id === undefined && !keep)) {
      state.showConversation();
      return;
    }
    const next = id === undefined
      ? { taskId: uid(), chat: [], chatDraft: "", agentMode: false, agentPlan: [] }
      : state.pausedTasks.find((task) => task.taskId === id);
    if (!next) return;
    const pausedTasks = state.pausedTasks.filter((task) => task.taskId !== next.taskId);
    if (keep) pausedTasks.unshift(captureTask(state));
    if (pausedTasks.length >= maxSessionTasks) {
      state.setStatus("This session holds eight tasks. Clear a task to make room.", "error");
      return;
    }

    // Keep the current task visible until Go confirms the same selection.
    // No live approvals, provider requests or handles are restored from a tab.
    set({ taskSwitching: true, sidebarDrawerOpen: false });
    try {
      await Agent.SelectTask(state.taskId, next.taskId);
      if (get().workspaceInstanceId !== state.workspaceInstanceId) return;
      set({
        ...next, pausedTasks, taskSwitching: false, assistantVisible: true, activePane: "conversation",
        agentAttempt: state.agentAttempt + 1, streamAttempt: state.streamAttempt + 1,
      });
    } catch (error) {
      if (get().workspaceInstanceId !== state.workspaceInstanceId) return;
      set({ taskSwitching: false });
      state.setStatus(errMessage(error), "error");
    }
  },
});
