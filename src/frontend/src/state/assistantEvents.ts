// Ordering buffers for agent and stream events that arrive before their run is known.
import type { ChatMsg, PlanStep, AgentEvent } from "./storeTypes";

export function settleAgentPlan(plan: PlanStep[]): PlanStep[] {
  return plan.map((step) => (step.status === "in_progress" ? { ...step, status: "todo" } : step));
}

// Keep visible explanations and audit warnings after backend transcript
// rollback. Their run identity keeps them out of ordinary Ask history.
export function retainAgentRunHistory(chat: ChatMsg[], runId: string, context: NonNullable<ChatMsg["agentHistoryContext"]>): ChatMsg[] {
  return chat.map((message) => message.runId === runId && message.role === "assistant"
    ? { ...message, streaming: false, agentHistoryContext: context } : message);
}

export function settlePendingAgentCards(chat: ChatMsg[], runId: string, stopped = false, receipt?: ChatMsg["stoppedReceipt"]): ChatMsg[] {
  return chat.map((message) =>
    message.runId === runId && message.role === "tool" && message.result === undefined && !message.continuePrompt
      ? {
          ...message, approval: message.approval === "pending" ? "denied" : message.approval, outcome: "canceled",
          stoppedMayHaveCompleted: stopped && message.approval !== "pending" && message.approval !== "denied",
          stoppedReceipt: message.approval === "approved" ? receipt : undefined,
        }
      : message.runId === runId && message.approval === "pending" ? { ...message, approval: "denied" } : message,
  );
}

interface AgentEventQueue {
  nextSeq: number;
  pending: Map<number, AgentEvent>;
}

// Wails handlers may run independently, so delivery order is not a valid run
// order. Keep early events by the backend-issued run id and release only a
// contiguous sequence after Agent.Start confirms which run belongs to this UI
// attempt. Unknown runs are never adopted from an event.
export const agentEventQueues = new Map<string, AgentEventQueue>();
export const agentEventQueueFailures = new Map<string, string>();
const MAX_EARLY_EVENT_IDS = 8;
const MAX_AGENT_PENDING_EVENTS = 512;
const MAX_STREAM_PENDING_EVENTS = 4096;

function evictOldestEventID<T>(queues: Map<string, T>, failures: Map<string, string>): void {
  const oldest = queues.keys().next().value as string | undefined;
  if (oldest !== undefined) {
    queues.delete(oldest);
    failures.delete(oldest);
  }
}

export function bufferAgentEvent(ev: AgentEvent): void {
  let queue = agentEventQueues.get(ev.runId);
  if (!queue) {
    if (agentEventQueues.size >= MAX_EARLY_EVENT_IDS) evictOldestEventID(agentEventQueues, agentEventQueueFailures);
    queue = { nextSeq: 1, pending: new Map() };
    agentEventQueues.set(ev.runId, queue);
  }
  if (!Number.isSafeInteger(ev.seq) || ev.seq === undefined || ev.seq <= 0) {
    agentEventQueueFailures.set(ev.runId, "Agent event was missing a valid backend sequence number; the run was stopped safely.");
    return;
  }
  if (ev.seq < queue.nextSeq || queue.pending.has(ev.seq)) return;
  if (ev.seq - queue.nextSeq >= MAX_AGENT_PENDING_EVENTS || queue.pending.size >= MAX_AGENT_PENDING_EVENTS) {
    queue.pending.clear();
    agentEventQueueFailures.set(ev.runId, "Agent event ordering exceeded the safe buffer limit; the run was stopped safely.");
    return;
  }
  queue.pending.set(ev.seq, ev);
}

export function takeReadyAgentEvents(runId: string): AgentEvent[] {
  const queue = agentEventQueues.get(runId);
  if (!queue) return [];
  const ready: AgentEvent[] = [];
  while (queue.pending.has(queue.nextSeq)) {
    ready.push(queue.pending.get(queue.nextSeq)!);
    queue.pending.delete(queue.nextSeq);
    queue.nextSeq++;
  }
  return ready;
}

type PendingStreamEvent =
  | { type: "delta"; delta: string; seq?: number }
  | { type: "done"; seq?: number }
  | { type: "error"; message: string; seq?: number };

interface StreamEventQueue {
  nextSeq: number;
  pending: Map<number, PendingStreamEvent>;
}

export const streamEventQueues = new Map<string, StreamEventQueue>();
export const streamEventQueueFailures = new Map<string, string>();

export function bufferStreamEvent(reqId: string, event: PendingStreamEvent): void {
  let queue = streamEventQueues.get(reqId);
  if (!queue) {
    if (streamEventQueues.size >= MAX_EARLY_EVENT_IDS) evictOldestEventID(streamEventQueues, streamEventQueueFailures);
    queue = { nextSeq: 1, pending: new Map() };
    streamEventQueues.set(reqId, queue);
  }
  if (!Number.isSafeInteger(event.seq) || event.seq === undefined || event.seq <= 0) {
    streamEventQueueFailures.set(reqId, "Assistant stream event was missing a valid backend sequence number; the request was stopped safely.");
    return;
  }
  if (event.seq < queue.nextSeq || queue.pending.has(event.seq)) return;
  if (event.seq - queue.nextSeq >= MAX_STREAM_PENDING_EVENTS || queue.pending.size >= MAX_STREAM_PENDING_EVENTS) {
    queue.pending.clear();
    streamEventQueueFailures.set(reqId, "Assistant stream ordering exceeded the safe buffer limit; the request was stopped safely.");
    return;
  }
  queue.pending.set(event.seq, event);
}

export function takeReadyStreamEvents(reqId: string): PendingStreamEvent[] {
  const queue = streamEventQueues.get(reqId);
  if (!queue) return [];
  const ready: PendingStreamEvent[] = [];
  while (queue.pending.has(queue.nextSeq)) {
    ready.push(queue.pending.get(queue.nextSeq)!);
    queue.pending.delete(queue.nextSeq);
    queue.nextSeq++;
  }
  return ready;
}
