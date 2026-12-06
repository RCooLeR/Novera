import type { StateCreator } from "zustand";
import { LLM, Agent, errMessage } from "../../api/services";
import type { ChatMsg, PlanStep, AgentEvent, State } from "../storeTypes";
import {
  settleAgentPlan,
  settlePendingAgentCards,
  agentEventQueues,
  agentEventQueueFailures,
  bufferAgentEvent,
  takeReadyAgentEvents,
  streamEventQueues,
  streamEventQueueFailures,
  bufferStreamEvent,
  takeReadyStreamEvents,
} from "../assistantEvents";
import { uid, invokeBestEffort } from "../operations";
import { MAX_CHAT_HISTORY, DEFAULT_OLLAMA_MODELS, mergeModels } from "../settingsState";
import { canReportWorkspaceDiagnostic, reportCancellationFailure } from "../reconcile";

export interface AssistantSlice {
  // assistant (LLM chat)
  assistantVisible: boolean;
  agentMode: boolean;
  chat: ChatMsg[];
  chatStreaming: boolean;
  models: string[];
  streamReqId: string | null;
  streamMsgId: string | null;
  streamAttempt: number;
  agentRunId: string | null;
  agentStarting: boolean; // true between Agent.Start dispatch and the run's first event
  agentAttempt: number;
  agentPlan: PlanStep[];
  conversationResetting: boolean;
  conversationResetAttempt: number;
  // actions — assistant
  toggleAssistant: () => void;
  toggleAgentMode: () => void;
  sendChat: (text: string) => Promise<void>;
  sendAgent: (text: string) => Promise<void>;
  approveAgent: (callId: string, approved: boolean, intentDigest?: string) => Promise<void>;
  handleAgentEvent: (ev: AgentEvent) => void;
  flushAgentEvents: (runId: string) => void;
  cancelChat: () => void;
  clearChat: () => void;
  appendDelta: (reqId: string, delta: string, seq?: number) => void;
  finishStream: (reqId: string, seq?: number) => void;
  failStream: (reqId: string, message: string, seq?: number) => void;
  flushStreamEvents: (reqId: string) => void;
  loadModels: (silent?: boolean) => Promise<void>;
}

let modelLoadAttemptCounter = 0;

export const createAssistantSlice: StateCreator<State, [], [], AssistantSlice> = (set, get) => ({
  assistantVisible: true,
  agentMode: false,
  chat: [],
  chatStreaming: false,
  models: DEFAULT_OLLAMA_MODELS,
  streamReqId: null,
  streamMsgId: null,
  streamAttempt: 0,
  agentRunId: null,
  agentStarting: false,
  agentAttempt: 0,
  agentPlan: [],
  conversationResetting: false,
  conversationResetAttempt: 0,

  toggleAssistant: () => set((st) => ({ assistantVisible: !st.assistantVisible })),
  toggleAgentMode: () => set((st) => ({ agentMode: !st.agentMode })),

  sendAgent: async (text: string) => {
    const content = text.trim();
    const st = get();
    if (!content || !st.isOpen || st.chatStreaming || st.workspaceTransitioning || st.conversationResetting) return;
    const workspaceInstanceId = st.workspaceInstanceId;
    agentEventQueues.clear();
    agentEventQueueFailures.clear();
    const attempt = st.agentAttempt + 1;
    const userMsg: ChatMsg = { id: uid(), role: "user", content };
    set((state) => ({
      chat: [...state.chat, userMsg],
      chatStreaming: true,
      agentStarting: true,
      agentRunId: null,
      agentAttempt: attempt,
      agentPlan: [],
    }));
    try {
      const runId = await Agent.Start(content);
      const current = get();
      if (current.agentAttempt !== attempt || !current.agentStarting || current.workspaceTransitioning) {
        const reportCancellationErrors = canReportWorkspaceDiagnostic(current, workspaceInstanceId);
        agentEventQueues.delete(runId);
        agentEventQueueFailures.delete(runId);
        invokeBestEffort(
          () => Agent.Cancel(runId),
          (error) => {
            if (reportCancellationErrors) reportCancellationFailure(get, workspaceInstanceId, "Agent", error);
          },
        );
        return;
      }
      for (const queuedRunId of agentEventQueues.keys()) {
        if (queuedRunId !== runId) {
          agentEventQueues.delete(queuedRunId);
          agentEventQueueFailures.delete(queuedRunId);
        }
      }
      set({ agentRunId: runId, agentStarting: false });
      get().flushAgentEvents(runId);
    } catch (e) {
      if (get().agentAttempt !== attempt) return;
      agentEventQueues.clear();
      agentEventQueueFailures.clear();
      set((state) => ({
        chat: [...state.chat, { id: uid(), role: "assistant", content: errMessage(e), error: true }],
        chatStreaming: false,
        agentStarting: false,
        agentRunId: null,
        agentAttempt: attempt + 1,
      }));
    }
  },

  approveAgent: async (callId: string, approved: boolean, intentDigest?: string) => {
    // Optimistically resolve the card (which hides its buttons, preventing a
    // double-submit while the call is in flight).
    set((st) => ({
      chat: st.chat.map((m) => (m.callId === callId ? { ...m, approval: approved ? "approved" : "denied" } : m)),
    }));
    try {
      if (intentDigest) await Agent.ApproveIntent(callId, intentDigest, approved);
      else await Agent.Approve(callId, approved);
    } catch (e) {
      // Roll the card back to pending so the user can retry.
      set((st) => ({
        chat: st.chat.map((m) => (m.callId === callId ? { ...m, approval: "pending" } : m)),
      }));
      get().setStatus(errMessage(e), "error");
    }
  },

  handleAgentEvent: (ev: AgentEvent) => {
    const state = get();
    if (ev.runId !== state.agentRunId && !state.agentStarting) return;
    bufferAgentEvent(ev);
    if (ev.runId === state.agentRunId) get().flushAgentEvents(ev.runId);
  },

  flushAgentEvents: (runId: string) => {
    const orderingFailure = agentEventQueueFailures.get(runId);
    if (orderingFailure) {
      const workspaceInstanceId = get().workspaceInstanceId;
      agentEventQueues.delete(runId);
      agentEventQueueFailures.delete(runId);
      invokeBestEffort(
        () => Agent.Cancel(runId),
        (error) => reportCancellationFailure(get, workspaceInstanceId, "Agent", error),
      );
      set((state) => ({
        chat: [
          ...settlePendingAgentCards(state.chat, runId).filter(
            (message) => !(message.role === "assistant" && message.runId === runId),
          ),
          { id: uid(), role: "assistant", content: orderingFailure, error: true },
        ],
        chatStreaming: false,
        agentRunId: null,
        agentStarting: false,
        agentAttempt: state.agentAttempt + 1,
        agentPlan: settleAgentPlan(state.agentPlan),
      }));
      return;
    }
    for (const ev of takeReadyAgentEvents(runId)) {
      if (get().agentRunId !== runId) {
        agentEventQueues.delete(runId);
        agentEventQueueFailures.delete(runId);
        return;
      }
      const match = (m: ChatMsg) => m.callId === ev.callId && m.runId === ev.runId;
    switch (ev.type) {
        case "assistant_text":
          set((st) => ({ chat: [...st.chat, { id: uid(), role: "assistant", content: ev.text ?? "", runId: ev.runId }] }));
        break;
      case "tool_call":
        if (ev.tool === "update_plan") break;
        set((st) => ({
          chat: st.chat.some(match)
            ? st.chat.map((m) => (match(m) ? { ...m, tool: ev.tool, args: ev.args } : m))
            : [
                ...st.chat,
                { id: uid(), role: "tool", content: "", tool: ev.tool, args: ev.args, callId: ev.callId, runId: ev.runId },
              ],
        }));
        break;
      case "approval_request":
        set((st) => {
          const exists = st.chat.some(match);
          return {
            chat: exists
              ? st.chat.map((m) =>
                  match(m)
                    ? {
                        ...m,
                        tool: m.tool ?? ev.tool,
                        args: m.args ?? ev.args,
                        intent: ev.intent,
                        intentDigest: ev.intentDigest,
                        expiresAt: ev.expiresAt,
                        approval: "pending",
                      }
                    : m,
                )
              : [
                  ...st.chat,
                  {
                    id: uid(),
                    role: "tool",
                    content: "",
                    tool: ev.tool,
                    args: ev.args,
                    callId: ev.callId,
                    runId: ev.runId,
                    intent: ev.intent,
                    intentDigest: ev.intentDigest,
                    expiresAt: ev.expiresAt,
                    approval: "pending",
                  },
                ],
          };
        });
        break;
      case "continue_request":
        set((st) => ({
          chat: [
            ...st.chat,
            { id: uid(), role: "tool", content: ev.text ?? "", continuePrompt: true, callId: ev.callId, runId: ev.runId, approval: "pending" },
          ],
        }));
        break;
      case "tool_result":
        if (ev.tool === "update_plan") break;
        set((st) => {
          const exists = st.chat.some(match);
          return {
            chat: exists
              ? st.chat.map((m) =>
                  match(m) ? { ...m, result: ev.result, approval: m.approval === "pending" ? undefined : m.approval } : m,
                )
              : [
                  ...st.chat,
                  { id: uid(), role: "tool", content: "", tool: ev.tool, result: ev.result, callId: ev.callId, runId: ev.runId },
                ],
          };
        });
        break;
      case "plan":
        set({ agentPlan: ev.plan ?? [] });
        break;
        case "done":
          agentEventQueues.delete(runId);
          agentEventQueueFailures.delete(runId);
          set((state) => ({
            chat: settlePendingAgentCards(state.chat, runId),
            chatStreaming: false,
          agentRunId: null,
          agentStarting: false,
          agentAttempt: state.agentAttempt + 1,
          agentPlan: settleAgentPlan(state.agentPlan),
        }));
        return;
        case "error":
          agentEventQueues.delete(runId);
          agentEventQueueFailures.delete(runId);
          set((state) => ({
            chat: [
              ...settlePendingAgentCards(state.chat, runId).filter(
                (message) => !(ev.rolledBack && message.role === "assistant" && message.runId === runId),
              ),
              { id: uid(), role: "assistant", content: ev.text ?? "Agent error", error: true },
            ],
          chatStreaming: false,
          agentRunId: null,
          agentStarting: false,
          agentAttempt: state.agentAttempt + 1,
          agentPlan: settleAgentPlan(state.agentPlan),
        }));
        return;
      }
    }
  },

  sendChat: async (text: string) => {
    const content = text.trim();
    if (!content || !get().isOpen || get().chatStreaming || get().workspaceTransitioning || get().conversationResetting) return;
    const st = get();
    const workspaceInstanceId = st.workspaceInstanceId;
    streamEventQueues.clear();
    streamEventQueueFailures.clear();
    const attempt = st.streamAttempt + 1;
    const userMsg: ChatMsg = { id: uid(), role: "user", content };
    const asstMsg: ChatMsg = { id: uid(), role: "assistant", content: "", streaming: true };
    // Recency window: keep only real user/assistant turns (tool/continue cards
    // and empty streaming placeholders are dropped) and send at most the last
    // MAX_CHAT_HISTORY of them.
    const history = [...st.chat, userMsg]
      .filter((m) => (m.role === "user" || m.role === "assistant") && m.content.trim() !== "")
      .slice(-MAX_CHAT_HISTORY)
      .map((m) => ({ role: m.role, content: m.content }));
    // Functional append so an event that interleaves before this set isn't lost.
    set((state) => ({
      chat: [...state.chat, userMsg, asstMsg],
      chatStreaming: true,
      streamReqId: null,
      streamMsgId: asstMsg.id,
      streamAttempt: attempt,
    }));

    // Ground the answer in the active file (Ask mode), capped.
    const active = st.tabs.find((t) => t.path === st.activePath && t.kind === "file");
    const context = active && !active.binary && !active.tooLarge ? active.content.slice(0, 24000) : "";

    try {
      const reqId = await LLM.Send({ messages: history, context, system: "" });
      const current = get();
      if (
        current.streamAttempt !== attempt ||
        current.streamMsgId !== asstMsg.id ||
        !current.chatStreaming ||
        current.workspaceTransitioning
      ) {
        const reportCancellationErrors = canReportWorkspaceDiagnostic(current, workspaceInstanceId);
        streamEventQueues.delete(reqId);
        streamEventQueueFailures.delete(reqId);
        invokeBestEffort(
          () => LLM.Cancel(reqId),
          (error) => {
            if (reportCancellationErrors) reportCancellationFailure(get, workspaceInstanceId, "Assistant request", error);
          },
        );
        return;
      }
      for (const queuedReqId of streamEventQueues.keys()) {
        if (queuedReqId !== reqId) {
          streamEventQueues.delete(queuedReqId);
          streamEventQueueFailures.delete(queuedReqId);
        }
      }
      set({ streamReqId: reqId });
      get().flushStreamEvents(reqId);
    } catch (e) {
      if (get().streamAttempt !== attempt) return;
      const msg = errMessage(e);
      streamEventQueues.clear();
      streamEventQueueFailures.clear();
      set((state) => ({
        chat: state.chat.map((m) => (m.id === asstMsg.id ? { ...m, content: msg, streaming: false, error: true } : m)),
        chatStreaming: false,
        streamReqId: null,
        streamMsgId: null,
        streamAttempt: attempt + 1,
      }));
    }
  },

  appendDelta: (reqId: string, delta: string, seq?: number) => {
    const state = get();
    if (reqId !== state.streamReqId && !(state.streamReqId === null && state.chatStreaming && state.streamMsgId)) return;
    bufferStreamEvent(reqId, { type: "delta", delta, seq });
    if (reqId === state.streamReqId) get().flushStreamEvents(reqId);
  },

  finishStream: (reqId: string, seq?: number) => {
    const state = get();
    if (reqId !== state.streamReqId && !(state.streamReqId === null && state.chatStreaming && state.streamMsgId)) return;
    bufferStreamEvent(reqId, { type: "done", seq });
    if (reqId === state.streamReqId) get().flushStreamEvents(reqId);
  },

  failStream: (reqId: string, message: string, seq?: number) => {
    const state = get();
    if (reqId !== state.streamReqId && !(state.streamReqId === null && state.chatStreaming && state.streamMsgId)) return;
    bufferStreamEvent(reqId, { type: "error", message, seq });
    if (reqId === state.streamReqId) get().flushStreamEvents(reqId);
  },

  flushStreamEvents: (reqId: string) => {
    const orderingFailure = streamEventQueueFailures.get(reqId);
    if (orderingFailure) {
      const workspaceInstanceId = get().workspaceInstanceId;
      streamEventQueues.delete(reqId);
      streamEventQueueFailures.delete(reqId);
      invokeBestEffort(
        () => LLM.Cancel(reqId),
        (error) => reportCancellationFailure(get, workspaceInstanceId, "Assistant request", error),
      );
      set((state) => ({
        chat: state.chat.map((m) =>
          m.id === state.streamMsgId ? { ...m, content: orderingFailure, streaming: false, error: true } : m,
        ),
        chatStreaming: false,
        streamReqId: null,
        streamMsgId: null,
        streamAttempt: state.streamAttempt + 1,
      }));
      return;
    }
    for (const event of takeReadyStreamEvents(reqId)) {
      const state = get();
      if (state.streamReqId !== reqId || !state.streamMsgId) {
        streamEventQueues.delete(reqId);
        streamEventQueueFailures.delete(reqId);
        return;
      }
      if (event.type === "delta") {
        set({ chat: state.chat.map((m) => (m.id === state.streamMsgId ? { ...m, content: m.content + event.delta } : m)) });
        continue;
      }
      streamEventQueues.delete(reqId);
      streamEventQueueFailures.delete(reqId);
      if (event.type === "done") {
        set((current) => ({
          chat: current.chat.map((m) => (m.id === current.streamMsgId ? { ...m, streaming: false } : m)),
          chatStreaming: false,
          streamReqId: null,
          streamMsgId: null,
          streamAttempt: current.streamAttempt + 1,
        }));
      } else {
        set((current) => ({
          chat: current.chat.map((m) =>
            m.id === current.streamMsgId
              ? { ...m, content: (m.content ? m.content + "\n\n" : "") + "⚠ " + event.message, streaming: false, error: true }
              : m,
          ),
          chatStreaming: false,
          streamReqId: null,
          streamMsgId: null,
          streamAttempt: current.streamAttempt + 1,
        }));
      }
      return;
    }
  },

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

  clearChat: () => {
    // Clearing mid-stream must also stop the in-flight run, or the backend keeps
    // streaming into a void and chatStreaming stays stuck (blocking the next send).
    get().cancelChat();
    const resetAttempt = get().conversationResetAttempt + 1;
    set({ chat: [], agentPlan: [], conversationResetting: true, conversationResetAttempt: resetAttempt });
    void Agent.ResetConversation().then(
      () => {
        if (get().conversationResetAttempt === resetAttempt) set({ conversationResetting: false });
      },
      (error) => {
        if (get().conversationResetAttempt !== resetAttempt) return;
        set({ conversationResetting: false });
        get().setStatus(errMessage(error), "error");
      },
    );
  },

  loadModels: async (silent = false) => {
    const attempt = ++modelLoadAttemptCounter;
    const llm = get().settings?.llm;
    const fallbackModels = llm?.provider === "ollama" ? DEFAULT_OLLAMA_MODELS : [];
    const provider = llm?.provider ?? "";
    const baseURL = llm?.baseURL ?? "";
    const isCurrent = () => {
      const current = get().settings?.llm;
      return (
        attempt === modelLoadAttemptCounter &&
        get().settingsError === null &&
        current?.provider === provider &&
        current?.baseURL === baseURL
      );
    };
    const settingsError = get().settingsError;
    if (settingsError) {
      if (!silent) get().setStatus(settingsError, "error");
      return;
    }
    if (!llm?.baseURL) {
      set({ models: fallbackModels });
      return;
    }
    try {
      const m = await LLM.ListModels();
      if (!isCurrent()) return;
      const models = mergeModels(fallbackModels, m);
      set({ models });
      // Auto-select a model on first run so chat works without manual setup.
      const cur = get().settings?.llm.model;
      if (!cur && models.length > 0) await get().saveLLMConfig({ model: models[0] });
    } catch (e) {
      if (!isCurrent()) return;
      set({ models: fallbackModels });
      const cur = get().settings?.llm.model;
      if (!cur && fallbackModels.length > 0) await get().saveLLMConfig({ model: fallbackModels[0] });
      if (!silent) get().setStatus(errMessage(e), "error");
    }
  },
});
