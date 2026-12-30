import type { StateCreator } from "zustand";
import { LLM, errMessage } from "../../api/services";
import type { ChatMsg, State, Tab } from "../storeTypes";
import { askContext, canAttach } from "../../lib/workspace/askContext";
import {
  streamEventQueues,
  streamEventQueueFailures,
  bufferStreamEvent,
  takeReadyStreamEvents,
} from "../assistantEvents";
import { uid, invokeBestEffort } from "../operations";
import { MAX_CHAT_HISTORY } from "../settingsState";
import { canReportWorkspaceDiagnostic, reportCancellationFailure } from "../reconcile";

export interface StreamSlice {
  streamReqId: string | null;
  streamMsgId: string | null;
  streamAttempt: number;
  sendChat: (text: string, attachment?: Tab) => Promise<void>;
  appendDelta: (reqId: string, delta: string, seq?: number) => void;
  finishStream: (reqId: string, seq?: number) => void;
  failStream: (reqId: string, message: string, seq?: number) => void;
  flushStreamEvents: (reqId: string) => void;
}

export const createStreamSlice: StateCreator<State, [], [], StreamSlice> = (set, get) => ({
  streamReqId: null,
  streamMsgId: null,
  streamAttempt: 0,

  sendChat: async (text: string, attachment?: Tab) => {
    const content = text.trim();
    if (!content || !get().isOpen || get().chatStreaming || get().taskSwitching || get().workspaceTransitioning || get().conversationResetting) return;
    const st = get();
    if (st.llmConfigSaving || st.settingsError) return;
    if (attachment && (!canAttach(attachment) || st.activePath !== attachment.path || !st.tabs.includes(attachment))) {
      st.setStatus("The attached file changed. Review the current file before sending.", "error");
      return;
    }
    const workspaceInstanceId = st.workspaceInstanceId;
    streamEventQueues.clear();
    streamEventQueueFailures.clear();
    const attempt = st.streamAttempt + 1;
    const userMsg: ChatMsg = { id: uid(), role: "user", content };
    const asstMsg: ChatMsg = { id: uid(), role: "assistant", content: "", streaming: true };
    // A failed request stays visible for review. Don't submit the error
    // text or duplicate its prompt when the user retries the draft.
    const history = [...st.chat.filter((m) => !m.agent && !m.runId && m.role !== "tool"), userMsg]
      .filter((m, index, messages) =>
        !m.error && m.content.trim() !== "" &&
        (m.role === "assistant" || (m.role === "user" && !messages[index + 1]?.error)))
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

    const context = attachment ? askContext(attachment) : "";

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
      void get().checkSettingsError();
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
          chatDraft: "",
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
});
