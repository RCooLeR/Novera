import type { State } from "./storeTypes";
import { isUnsavedResourceTab } from "./reconcile";

// The renderer owns drafts and session history. Native window close must check
// these at request time, alongside the independent file-dirty check.
export function sessionWarnings(state: State, departure: "folder" | "quit" = "folder"): string[] {
  const warnings: string[] = [];
  if (Object.entries(state.dbSql).some(([id, sql]) => sql.trim() && sql !== state.dbGeneratedSql[id])) {
    warnings.push("Unsaved SQL queries will be cleared.");
  }
  if (departure === "quit") {
    if (state.retainedEdits.some((edit) => !edit.savedCopy)) warnings.push("Recovered large-file edits will be lost. Copy or reopen them before quitting.");
    if (state.retainedEditsError) warnings.push("Large-file recovery could not be checked.");
    if (Object.values(state.gitCommitDrafts).some((draft) => draft.trim())) warnings.push("Commit message drafts will be lost.");
    if (state.workspaceTransitioning) warnings.push("The folder change is still in progress.");
    if (state.saveCopyBusy) warnings.push("Saving a copy is still in progress. The copy may be incomplete.");
  }
  const tasks = state.pausedTasks.length + Number(Boolean(state.chat.length || state.chatDraft || state.agentPlan.length));
  if (tasks) warnings.push("This folder has " + tasks + (tasks === 1 ? " task." : " tasks.") + " History and drafts will be cleared.");
  if (state.chatStreaming) warnings.push("The current response or approval will stop.");
  if (state.terminalSessionId) warnings.push("The terminal session will close.");
  if (state.bigFileJob || state.jobs.some((job) => job.status === "running")) {
    warnings.push(departure === "quit" ? "Running jobs will stop. Output may be incomplete." : "Background jobs can continue in the previous folder. Check Jobs for their output.");
  }
  return warnings;
}

export function needsCloseReview(state: State): boolean {
  return state.tabs.some(isUnsavedResourceTab) || sessionWarnings(state, "quit").length > 0;
}

export function closeIdentity(state: State): string {
  return JSON.stringify([
    state.workspaceTransitioning, state.saveCopyBusy, state.dbSql, state.gitCommitDrafts,
    state.retainedEdits.map((edit) => [edit.fileId, edit.revision]), state.retainedEditsError,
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
  if (state.draftRecoveryPending.length || state.draftRecoveryWorking || state.tabs.some(isUnsavedResourceTab)) return true;
  return sessionWarnings(state, "quit").length > 0 &&
    (!current || current.expires <= Date.now() || current.identity !== closeIdentity(state));
}
