import type { StateCreator } from "zustand";
import { LLM, Agent, errMessage } from "../../api/services";
import type { ChatMsg, State } from "../storeTypes";
import {
  settleAgentPlan,
  retainAgentRunHistory,
  settlePendingAgentCards,
  agentEventQueues,
  agentEventQueueFailures,
  streamEventQueues,
  streamEventQueueFailures,
} from "../assistantEvents";
import { invokeBestEffort } from "../operations";
import { mergeModels } from "../settingsState";
import { sameLLMEndpoint, validLLMBaseURL } from "../llmProviderSettings";
import { canReportWorkspaceDiagnostic, reportCancellationFailure } from "../reconcile";

export interface AssistantSlice {
  // assistant (LLM chat)
  agentMode: boolean;
  chatDraft: string;
  setChatDraft: (text: string) => void;
  chat: ChatMsg[];
  chatStreaming: boolean;
  models: string[];
  modelsLoading: boolean;
  modelsLoaded: boolean;
  modelsError: string | null;
  conversationResetting: boolean;
  conversationResetAttempt: number;
  clearChatReviewOpen: boolean;
  // actions — assistant
  toggleAgentMode: () => void;
  cancelChat: () => void;
  clearChat: () => void;
  requestClearChat: () => void;
  cancelClearChat: () => void;
  loadModels: (silent?: boolean) => Promise<void>;
  invalidateModels: () => void;
}

let modelLoadAttemptCounter = 0;

export const createAssistantSlice: StateCreator<State, [], [], AssistantSlice> = (set, get) => ({
  agentMode: false,
  chatDraft: "",
  setChatDraft: (chatDraft) => set({ chatDraft }),
  chat: [],
  chatStreaming: false,
  models: [],
  modelsLoading: false,
  modelsLoaded: false,
  modelsError: null,
  conversationResetting: false,
  conversationResetAttempt: 0,
  clearChatReviewOpen: false,

  toggleAgentMode: () => set((st) => ({ agentMode: !st.agentMode })),

  cancelChat: () => {
    const state = get();
    const workspaceInstanceId = state.workspaceInstanceId;
    const reportCancellationErrors = canReportWorkspaceDiagnostic(state, workspaceInstanceId);
    if (state.streamReqId) {
      invokeBestEffort(
        () => LLM.Cancel(state.streamReqId!),
        (error) => {
          if (reportCancellationErrors) reportCancellationFailure(get, workspaceInstanceId, "Assistant request", error);
        },
      );
    }
    if (state.agentRunId || state.agentStarting) {
      if (state.agentStopping) return;
      set((current) => ({ agentStopping: true, chatStreaming: true,
        chat: current.chat.map((message) => message.runId === state.agentRunId && message.approval === "pending"
          ? { ...message, approval: "denied" } : message),
      }));
      // Start owns the unknown ID until its bridge reply arrives. It will
      // adopt that identity only long enough to send this pending cancellation.
      if (!state.agentRunId) return;
      const runId = state.agentRunId;
      const currentRun = () => {
        const current = get();
        return current.workspaceInstanceId === workspaceInstanceId && current.taskId === state.taskId &&
          current.agentRunId === runId && current.agentStopping;
      };
      const finishCancellation = () => {
        if (!currentRun()) return;
        const hadTool = get().chat.some((message) => message.runId === runId && message.role === "tool" && !message.continuePrompt);
        const seq = agentEventQueues.get(runId)?.nextSeq;
        const receipt = seq && !agentEventQueueFailures.has(runId) ? { workspaceInstanceId, seq } : undefined;
        agentEventQueues.delete(runId);
        agentEventQueueFailures.delete(runId);
        set((current) => ({
          chat: settlePendingAgentCards(retainAgentRunHistory(current.chat, runId, "stopped"), runId, true, receipt),
          chatStreaming: false, agentRunId: null, agentStarting: false, agentStopping: false,
          agentAttempt: current.agentAttempt + 1, agentPlan: settleAgentPlan(current.agentPlan),
        }));
        if (hadTool) get().refreshWorkspaceFiles();
      };
      const failedCancellation = (error: unknown) => {
        if (!currentRun()) return;
        set({ agentStopping: false });
        if (reportCancellationErrors) reportCancellationFailure(get, workspaceInstanceId, "Agent", error);
      };
      try {
        void Promise.resolve(Agent.Cancel(runId)).then(finishCancellation, failedCancellation);
      } catch (error) {
        failedCancellation(error);
      }
      return;
    }
    agentEventQueues.clear();
    agentEventQueueFailures.clear();
    streamEventQueues.clear();
    streamEventQueueFailures.clear();
    set((current) => ({
      chat: current.chat.map((m) => {
        let nm = m;
        if (m.id === current.streamMsgId) nm = { ...nm, streaming: false };
        // A pending approval can never resolve once the run is cancelled — mark
        // it denied so its tool card doesn't sit "Awaiting approval" forever.
        if (nm.approval === "pending") nm = { ...nm, approval: "denied" };
        if (nm.role === "tool" && nm.runId === current.agentRunId && nm.result === undefined && !nm.continuePrompt) {
          nm = { ...nm, outcome: "canceled" };
        }
        return nm;
      }),
      chatStreaming: false,
      streamReqId: null,
      streamMsgId: null,
      streamAttempt: current.streamAttempt + 1,
      agentRunId: null,
      agentStarting: false,
      agentStopping: false,
      agentAttempt: current.agentAttempt + 1,
      agentPlan: settleAgentPlan(current.agentPlan),
    }));
  },

  requestClearChat: () => {
    const state = get();
    if ((!state.chat.length && !state.chatDraft) || state.taskSwitching || state.workspaceTransitioning || state.conversationResetting) return;
    set({ clearChatReviewOpen: true });
  },
  cancelClearChat: () => set({ clearChatReviewOpen: false }),

  clearChat: () => {
    if (get().workspaceTransitioning || get().taskSwitching || get().conversationResetting) return;
    // Clearing mid-stream must also stop the in-flight run, or the backend keeps
    // streaming into a void and chatStreaming stays stuck (blocking the next send).
    get().cancelChat();
    const resetAttempt = get().conversationResetAttempt + 1;
    set({ clearChatReviewOpen: false, conversationResetting: true, conversationResetAttempt: resetAttempt });
    void Agent.ResetConversation().then(
      () => {
        if (get().conversationResetAttempt === resetAttempt) {
          set({ chat: [], chatDraft: "", agentPlan: [], agentMode: false, conversationResetting: false,
            agentStopping: false, agentStarting: false, agentRunId: null, chatStreaming: false });
        }
      },
      (error) => {
        if (get().conversationResetAttempt !== resetAttempt) return;
        set({ conversationResetting: false });
        get().setStatus(errMessage(error), "error");
      },
    );
  },

  invalidateModels: () => {
    modelLoadAttemptCounter++;
    set({ models: [], modelsLoading: false, modelsLoaded: false, modelsError: null });
  },

  loadModels: async (silent = false) => {
    const { settings, settingsError, llmConfigSaving } = get();
    const llm = settings?.llm;
    if (settingsError) {
      if (!silent) get().setStatus(settingsError, "error");
      return;
    }
    if (llmConfigSaving || !llm || !validLLMBaseURL(llm.baseURL)) return;

    const attempt = ++modelLoadAttemptCounter;
    const isCurrent = () => {
      const { settings, settingsError } = get();
      const current = settings?.llm;
      return attempt === modelLoadAttemptCounter && !settingsError && current !== undefined &&
        sameLLMEndpoint(current, llm) && current.apiKeyRef === llm.apiKeyRef;
    };
    set({ modelsLoading: true, modelsError: null });
    try {
      const discovered = await LLM.ListModels();
      if (!isCurrent()) return;
      set({ models: mergeModels([], discovered), modelsLoaded: true });
    } catch (e) {
      if (!isCurrent()) return;
      const message = errMessage(e);
      set({ models: [], modelsLoaded: false, modelsError: message });
      if (!silent) get().setStatus(message, "error");
    } finally {
      if (attempt === modelLoadAttemptCounter) set({ modelsLoading: false });
    }
  },
});
