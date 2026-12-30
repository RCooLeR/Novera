import type { StateCreator } from "zustand";
import { Agent, errMessage } from "../../api/services";
import type { ChatMsg, PlanStep, AgentEvent, State } from "../storeTypes";
import {
  settleAgentPlan,
  retainAgentRunHistory,
  settlePendingAgentCards,
  agentEventQueues,
  agentEventQueueFailures,
  bufferAgentEvent,
  takeReadyAgentEvents,
} from "../assistantEvents";
import { uid, invokeBestEffort } from "../operations";
import { canReportWorkspaceDiagnostic, reportCancellationFailure } from "../reconcile";

const reviewedFileTools = new Set([
  "write_file", "apply_edit", "append_file", "apply_patch", "copy_file", "move_file", "delete_file", "rollback_file_mutation",
]);
const fileMutationTools = new Set([
  ...reviewedFileTools,
  "run_command", "csv_to_sql", "extract_dump_table", "dump_table_to_csv", "clean_sql_dump", "csv_select_columns",
  "csv_add_column", "split_dump", "create_artifact",
]);

export interface AgentSlice {
  agentRunId: string | null;
  agentStopping: boolean;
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
  agentStopping: false,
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
      agentStopping: false,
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
      const stopping = current.agentStopping;
      set({ agentRunId: runId, agentStarting: false, agentStopping: false });
      if (stopping) get().cancelChat();
      get().flushAgentEvents(runId);
    } catch (e) {
      void get().checkSettingsError();
      if (get().agentAttempt !== attempt) return;
      agentEventQueues.clear();
      agentEventQueueFailures.clear();
      set((state) => ({
        chat: [...state.chat, { id: uid(), role: "assistant", content: errMessage(e), agent: true, error: true }],
        chatStreaming: false,
        agentStarting: false,
        agentStopping: false,
        agentRunId: null,
        agentAttempt: attempt + 1,
      }));
    }
  },

  approveAgent: async (callId: string, approved: boolean, intentDigest?: string) => {
    const { chat, agentRunId, agentStopping, taskId, workspaceInstanceId } = get();
    const card = chat.find((m) => m.callId === callId && m.runId === agentRunId);
    if (agentStopping || !agentRunId || !card || card.approval !== "pending" || card.result !== undefined) return;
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
      if (current.workspaceInstanceId !== workspaceInstanceId || current.taskId !== taskId || current.agentRunId !== agentRunId || current.agentStopping) return;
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
    // Cancel may resolve before Wails delivers a committed file receipt.
    // Only settle the matching approved card. Never resume an old run.
    if (ev.runId !== state.agentRunId && ev.type === "tool_result" && ev.outcome === "success" &&
        ev.tool && reviewedFileTools.has(ev.tool) && ev.callId && typeof ev.result === "string" &&
        state.workspaceTrusted && !state.workspaceTransitioning) {
      const card = state.chat.find((message) => message.stoppedReceipt?.workspaceInstanceId === state.workspaceInstanceId &&
        message.stoppedReceipt.seq === ev.seq && message.runId === ev.runId && message.callId === ev.callId &&
        message.tool === ev.tool && message.approval === "approved" && message.stoppedMayHaveCompleted);
      if (card) {
        set({ chat: state.chat.map((message) => message === card
          ? { ...message, result: ev.result, outcome: "success", stoppedReceipt: undefined, stoppedMayHaveCompleted: false }
          : message) });
        get().refreshWorkspaceFiles();
        return;
      }
    }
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
          ...settlePendingAgentCards(retainAgentRunHistory(state.chat, runId, "interrupted"), runId, true),
          { id: uid(), role: "assistant", content: orderingFailure, error: true },
        ],
        chatStreaming: false,
        agentRunId: null,
        agentStarting: false,
        agentStopping: false,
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
                          approval: st.agentStopping ? "denied" : "pending",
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
                      approval: st.agentStopping ? "denied" : "pending",
                    },
                  ],
            };
          });
          break;
        case "continue_request":
          set((st) => ({
            chat: [
              ...st.chat,
              { id: uid(), role: "tool", content: ev.text ?? "", continuePrompt: true, callId: ev.callId, runId: ev.runId, approval: st.agentStopping ? "denied" : "pending" },
            ],
          }));
          break;
        case "tool_result": {
          if (ev.tool === "update_plan") break;
          const approved = get().chat.find(match)?.approval === "approved";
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
          // Approved mutations and failed commands can still change files.
          // New outputs may not have a watcher because they were never opened.
          if (ev.tool && fileMutationTools.has(ev.tool) && (approved || ev.outcome === "success" ||
            (ev.tool === "run_command" && (ev.outcome === "error" || ev.outcome === "canceled")))) get().refreshWorkspaceFiles();
          break;
        }
        case "plan":
          set({ agentPlan: ev.plan ?? [] });
          break;
        case "done": {
          const stopping = get().agentStopping;
          const hadTool = get().chat.some((message) => message.runId === runId && message.role === "tool" && !message.continuePrompt);
          agentEventQueues.delete(runId);
          agentEventQueueFailures.delete(runId);
          set((state) => ({
            chat: settlePendingAgentCards(state.chat, runId, stopping),
            chatDraft: "",
            chatStreaming: false,
            agentRunId: null,
            agentStarting: false,
            agentStopping: false,
            agentAttempt: state.agentAttempt + 1,
            agentPlan: settleAgentPlan(state.agentPlan),
          }));
          if (stopping && hadTool) get().refreshWorkspaceFiles();
          return;
        }
        case "error": {
          const stopping = get().agentStopping || ev.canceled === true;
          const hadTool = get().chat.some((message) => message.runId === runId && message.role === "tool" && !message.continuePrompt);
          agentEventQueues.delete(runId);
          agentEventQueueFailures.delete(runId);
          set((state) => ({
            chat: [
              ...settlePendingAgentCards(ev.rolledBack
                ? retainAgentRunHistory(state.chat, runId, stopping ? "stopped" : "rolledBack")
                : stopping ? retainAgentRunHistory(state.chat, runId, "interrupted") : state.chat, runId, stopping),
              { id: uid(), role: "assistant", content: ev.text ?? "Agent error", error: true },
            ],
            chatStreaming: false,
            agentRunId: null,
            agentStarting: false,
            agentStopping: false,
            agentAttempt: state.agentAttempt + 1,
            agentPlan: settleAgentPlan(state.agentPlan),
          }));
          if (stopping && hadTool) get().refreshWorkspaceFiles();
          return;
        }
      }
    }
  },
});
