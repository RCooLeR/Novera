import type { StateCreator } from "zustand";
import { Agent, errMessage } from "../../api/services";
import type { ChatMsg, PlanStep, AgentEvent, State } from "../storeTypes";
import {
  settleAgentPlan,
  settlePendingAgentCards,
  agentEventQueues,
  agentEventQueueFailures,
  bufferAgentEvent,
  takeReadyAgentEvents,
} from "../assistantEvents";
import { uid, invokeBestEffort } from "../operations";
import { canReportWorkspaceDiagnostic, reportCancellationFailure } from "../reconcile";

const fileMutationTools = new Set([
  "write_file", "apply_edit", "append_file", "apply_patch", "copy_file", "move_file", "delete_file", "rollback_file_mutation",
]);

export interface AgentSlice {
  agentRunId: string | null;
  agentStarting: boolean; // true between Agent.Start dispatch and the run's first event
  agentAttempt: number;
  agentPlan: PlanStep[];
  sendAgent: (text: string) => Promise<void>;
  approveAgent: (callId: string, approved: boolean, intentDigest?: string) => Promise<void>;
  handleAgentEvent: (ev: AgentEvent) => void;
  flushAgentEvents: (runId: string) => void;
}

export const createAgentSlice: StateCreator<State, [], [], AgentSlice> = (set, get) => ({
  agentRunId: null,
  agentStarting: false,
  agentAttempt: 0,
  agentPlan: [],

  sendAgent: async (text: string) => {
    const content = text.trim();
    const st = get();
    if (!content || !st.isOpen || st.chatStreaming || st.taskSwitching || st.workspaceTransitioning || st.conversationResetting) return;
    if (st.llmConfigSaving || st.settingsError || !st.workspaceTrusted) return;
    const workspaceInstanceId = st.workspaceInstanceId;
    agentEventQueues.clear();
    agentEventQueueFailures.clear();
    const attempt = st.agentAttempt + 1;
    const userMsg: ChatMsg = { id: uid(), role: "user", content, agent: true };
    set((state) => ({
      chat: [...state.chat, userMsg],
      chatStreaming: true,
      agentStarting: true,
      agentRunId: null,
      agentAttempt: attempt,
      agentPlan: [],
    }));
    try {
      const runId = await (st.taskId ? Agent.StartTask(st.taskId, content) : Agent.Start(content));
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
        chat: [...state.chat, { id: uid(), role: "assistant", content: errMessage(e), agent: true, error: true }],
        chatStreaming: false,
        agentStarting: false,
        agentRunId: null,
        agentAttempt: attempt + 1,
      }));
    }
  },

  approveAgent: async (callId: string, approved: boolean, intentDigest?: string) => {
    const { chat, agentRunId, taskId, workspaceInstanceId } = get();
    const card = chat.find((m) => m.callId === callId && m.runId === agentRunId);
    if (!agentRunId || !card || card.approval !== "pending" || card.result !== undefined) return;
    if (card.continuePrompt ? intentDigest !== undefined : !intentDigest || card.intentDigest !== intentDigest) return;
    if (approved && !card.continuePrompt && !(Date.parse(card.expiresAt ?? "") > Date.now())) return;
    set((state) => ({
      chat: state.chat.map((m) => m === card ? { ...m, approval: approved ? "approved" : "denied" } : m),
    }));
    try {
      if (intentDigest) await Agent.ApproveIntent(callId, intentDigest, approved);
      else await Agent.Approve(callId, approved);
    } catch (error) {
      const current = get();
      if (current.workspaceInstanceId !== workspaceInstanceId || current.taskId !== taskId || current.agentRunId !== agentRunId) return;
      const expired = !card.continuePrompt && Date.parse(card.expiresAt ?? "") <= Date.now();
      set({
        chat: current.chat.map((m) =>
          m.id === card.id && m.result === undefined && !m.outcome
            ? expired ? { ...m, approval: undefined, outcome: "timed_out" } : { ...m, approval: "pending" }
            : m,
        ),
      });
      current.setStatus(errMessage(error), "error");
    }
  },

  handleAgentEvent: (ev: AgentEvent) => {
    const state = get();
    if ((ev.taskId ?? "") !== state.taskId || state.taskSwitching) return;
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
        case "audit_warning":
          set((st) => ({
            chat: [...st.chat, { id: uid(), role: "assistant", content: ev.text ?? "Audit log unavailable", error: true, runId: ev.runId }],
          }));
          break;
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
                          tool: ev.tool,
                          args: ev.args,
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
                    match(m) ? { ...m, result: ev.result, outcome: ev.outcome, approval: m.approval === "pending" ? undefined : m.approval } : m,
                  )
                : [
                    ...st.chat,
                    { id: uid(), role: "tool", content: "", tool: ev.tool, result: ev.result, outcome: ev.outcome, callId: ev.callId, runId: ev.runId },
                  ],
            };
          });
          // Workspace writes from these tools can be suppressed by the native
          // filesystem watcher. Reconcile after the ordered backend success.
          if (ev.outcome === "success" && ev.tool && fileMutationTools.has(ev.tool)) get().refreshWorkspaceFiles();
          break;
        case "plan":
          set({ agentPlan: ev.plan ?? [] });
          break;
        case "done":
          agentEventQueues.delete(runId);
          agentEventQueueFailures.delete(runId);
          set((state) => ({
            chat: settlePendingAgentCards(state.chat, runId),
            chatDraft: "",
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
});
