import type { State } from "./storeTypes";
import { isUnsavedResourceTab } from "./reconcile";

// The renderer owns drafts and session history. Native window close must check
// these at request time, alongside the independent file-dirty check.
export function sessionWarnings(state: State): string[] {
  const warnings: string[] = [];
  const tasks = state.pausedTasks.length + Number(Boolean(state.chat.length || state.chatDraft || state.agentPlan.length));
  if (tasks) warnings.push("This folder has " + tasks + (tasks === 1 ? " task." : " tasks.") + " History and drafts will be cleared.");
  if (state.chatStreaming) warnings.push("The current response or approval will stop.");
  if (state.terminalSessionId) warnings.push("The terminal session will close.");
  if (state.bigFileJob || state.jobs.some((job) => job.status === "running")) {
    warnings.push("A job is still running. Check its output before leaving.");
  }
  return warnings;
}

export function needsCloseReview(state: State): boolean {
  return state.tabs.some(isUnsavedResourceTab) || sessionWarnings(state).length > 0;
}

function closeIdentity(state: State): string {
  return JSON.stringify([
    state.workspaceInstanceId, state.taskId, state.pausedTasks.map((task) => task.taskId),
    state.agentAttempt, state.streamAttempt, state.chatDraft, state.terminalSessionId,
    state.bigFileJob?.id, state.jobs.filter((job) => job.status === "running").map((job) => job.id),
  ]);
}

let consent: { identity: string; expires: number } | null = null;

export function confirmSessionClose(state: State) {
  consent = { identity: closeIdentity(state), expires: Date.now() + 5000 };
}

export function cancelSessionClose() {
  consent = null;
}

export function blockNativeClose(state: State): boolean {
  const current = consent;
  consent = null;
  if (state.draftRecoveryPending.length || state.draftRecoveryWorking || state.tabs.some(isUnsavedResourceTab) || state.saveCopyBusy || state.workspaceTransitioning) return true;
  return sessionWarnings(state).length > 0 &&
    (!current || current.expires <= Date.now() || current.identity !== closeIdentity(state));
}
