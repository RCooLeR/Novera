import type { StateCreator } from "zustand";
import { LLM, Agent, errMessage } from "../../api/services";
import type { ChatMsg, State } from "../storeTypes";
import {
  settleAgentPlan,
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
    if (state.agentRunId) {
      invokeBestEffort(
        () => Agent.Cancel(state.agentRunId!),
        (error) => {
          if (reportCancellationErrors) reportCancellationFailure(get, workspaceInstanceId, "Agent", error);
        },
      );
    }
    agentEventQueues.clear();
    agentEventQueueFailures.clear();
    streamEventQueues.clear();
    streamEventQueueFailures.clear();
    set((current) => ({
      chat: current.chat.filter((m) => !(current.agentRunId && m.role === "assistant" && m.runId === current.agentRunId)).map((m) => {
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
          set({ chat: [], chatDraft: "", agentPlan: [], agentMode: false, conversationResetting: false });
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
