// Pure helpers that remap or prune store state after renames, deletes and stale results.
import { errMessage, type Entry, type GitStatus } from "../api/services";
import { languageForPath } from "../lib/workspace/lang";
import type { ToolResult, PendingFileOp, Tab, State } from "./storeTypes";
import { pathAtOrBelow, type GitMutationOutcome } from "./operations";

export const dirOf = (rel: string): string => {
  const i = rel.lastIndexOf("/");
  return i >= 0 ? rel.slice(0, i) : "";
};
const remapPath = (path: string, oldRel: string, newRel: string): string => {
  if (path === oldRel) return newRel;
  if (path.startsWith(oldRel + "/")) return newRel + path.slice(oldRel.length);
  return path;
};

export function tabResourcePath(tab: Tab): string | null {
  if (tab.kind === "file") return tab.path;
  if (tab.kind === "table" || tab.kind === "diff") return tab.rel ?? null;
  return null;
}

// Remap any workspace-backed tab kind when a file or its parent folder is
// renamed. Recompute every path-derived field together: the Monaco model key,
// label, language, table rel, and staged/unstaged diff key must never disagree.
function remapTab(t: Tab, oldRel: string, newRel: string): Tab {
  if (t.kind === "file") {
    const path = remapPath(t.path, oldRel, newRel);
    return path === t.path ? t : { ...t, path, name: baseName(path), language: languageForPath(path) };
  }
  if (t.kind === "table" && t.rel) {
    const rel = remapPath(t.rel, oldRel, newRel);
    return rel === t.rel ? t : { ...t, rel, path: rel, name: baseName(rel) };
  }
  if (t.kind === "diff" && t.rel) {
    const rel = remapPath(t.rel, oldRel, newRel);
    if (rel === t.rel) return t;
    // Preserve the staged/unstaged discriminator embedded in the tab key.
    const staged = t.path.startsWith("diff:s:");
    const prefix = staged ? "diff:s:" : "diff:u:";
    return {
      ...t,
      rel,
      path: `${prefix}${rel}`,
      name: `${baseName(rel)} ${staged ? "(staged)" : "(working tree)"}`,
      language: languageForPath(rel),
    };
  }
  return t; // db tabs aren't affected by file renames
}

export function baseName(p: string): string {
  const parts = p.replace(/\\/g, "/").split("/").filter(Boolean);
  return parts[parts.length - 1] || p;
}

function remapRecordKeys<T>(record: Record<string, T>, oldRel: string, newRel: string): Record<string, T> {
  const next: Record<string, T> = {};
  for (const [path, value] of Object.entries(record)) next[remapPath(path, oldRel, newRel)] = value;
  return next;
}

function removeRecordPathKeys<T>(record: Record<string, T>, rel: string): Record<string, T> {
  return Object.fromEntries(Object.entries(record).filter(([path]) => !pathAtOrBelow(path, rel)));
}

function remapEntry(entry: Entry, oldRel: string, newRel: string): Entry {
  const path = remapPath(entry.path, oldRel, newRel);
  return path === entry.path ? entry : { ...entry, path, name: baseName(path) };
}

function remapToolResult(result: ToolResult | null, oldRel: string, newRel: string): ToolResult | null {
  if (!result || result.kind === "error") return result;
  const rel = remapPath(result.rel, oldRel, newRel);
  if (rel === result.rel && (result.kind !== "sql" || remapPath(result.out, oldRel, newRel) === result.out)) return result;
  const oldName = baseName(result.rel);
  const title = oldName === baseName(rel) ? result.title : result.title.replace(oldName, baseName(rel));
  if (result.kind === "sql") return { ...result, title, rel, out: remapPath(result.out, oldRel, newRel) };
  return { ...result, title, rel };
}

function deleteToolResult(result: ToolResult | null, rel: string): ToolResult | null {
  if (!result || result.kind === "error") return result;
  if (pathAtOrBelow(result.rel, rel)) return null;
  if (result.kind === "sql" && pathAtOrBelow(result.out, rel)) return null;
  return result;
}

function remapGitStatus(status: GitStatus | null, oldRel: string, newRel: string): GitStatus | null {
  if (!status) return null;
  const remapChange = <T extends { path: string; oldPath: string }>(change: T): T => ({
    ...change,
    path: remapPath(change.path, oldRel, newRel),
    oldPath: change.oldPath ? remapPath(change.oldPath, oldRel, newRel) : change.oldPath,
  });
  return {
    ...status,
    staged: status.staged.map(remapChange),
    unstaged: status.unstaged.map(remapChange),
  };
}

function filterDeletedGitStatus(status: GitStatus | null, rel: string): GitStatus | null {
  if (!status) return null;
  const keep = (change: { path: string; oldPath: string }) =>
    !pathAtOrBelow(change.path, rel) && (!change.oldPath || !pathAtOrBelow(change.oldPath, rel));
  return { ...status, staged: status.staged.filter(keep), unstaged: status.unstaged.filter(keep) };
}

function remapPendingFileOp(op: PendingFileOp | null, oldRel: string, newRel: string): PendingFileOp | null {
  if (!op) return null;
  const targetRel = remapPath(op.targetRel, oldRel, newRel);
  return {
    ...op,
    targetRel,
    initial: op.type === "rename" && targetRel !== op.targetRel ? baseName(targetRel) : op.initial,
  };
}

export function isEditableDirtyTab(tab: Tab): boolean {
  return tab.kind === "file" && !tab.binary && !tab.tooLarge && tab.content !== tab.savedContent;
}

export function isUnsavedResourceTab(tab: Tab): boolean {
	return isEditableDirtyTab(tab) || (tab.kind === "file" && !!tab.largeFileDirty);
}

export function affectedTabs(state: State, rel: string): Tab[] {
  return state.tabs.filter((tab) => {
    const path = tabResourcePath(tab);
    return path !== null && pathAtOrBelow(path, rel);
  });
}

export function knownRenameDestination(state: State, oldRel: string, newRel: string): boolean {
  if (state.allFiles.some((path) => path === newRel && !pathAtOrBelow(path, oldRel))) return true;
  if (
    state.tabs.some((tab) => {
      const path = tabResourcePath(tab);
      return path === newRel && !pathAtOrBelow(path, oldRel);
    })
  ) {
    return true;
  }
  return Object.values(state.childrenByPath).some((entries) =>
    entries.some((entry) => entry.path === newRel && !pathAtOrBelow(entry.path, oldRel)),
  );
}

export function reconcileRenameState(state: State, oldRel: string, newRel: string): Partial<State> {
  const activeIndex = state.tabs.findIndex((tab) => tab.path === state.activePath);
  const tabs = state.tabs.map((tab) => remapTab(tab, oldRel, newRel));
  const childrenByPath = remapRecordKeys(state.childrenByPath, oldRel, newRel);
  for (const [path, entries] of Object.entries(childrenByPath)) {
    childrenByPath[path] = entries.map((entry) => remapEntry(entry, oldRel, newRel));
  }
  const loadingPath = remapRecordKeys(state.loadingPath, oldRel, newRel);
  for (const path of Object.keys(loadingPath)) {
    if (pathAtOrBelow(path, newRel)) loadingPath[path] = false;
  }
  return {
    tabs,
    activePath: activeIndex >= 0 ? tabs[activeIndex].path : state.activePath,
    selectedPath: state.selectedPath ? remapPath(state.selectedPath, oldRel, newRel) : null,
    childrenByPath,
    expanded: remapRecordKeys(state.expanded, oldRel, newRel),
    loadingPath,
    fileMenu: state.fileMenu
      ? (() => {
          const rel = remapPath(state.fileMenu.rel, oldRel, newRel);
          return rel === state.fileMenu.rel ? state.fileMenu : { ...state.fileMenu, rel, name: baseName(rel) };
        })()
      : null,
    pendingFileOp: remapPendingFileOp(state.pendingFileOp, oldRel, newRel),
    pendingDelete: state.pendingDelete
      ? (() => {
          const rel = remapPath(state.pendingDelete.rel, oldRel, newRel);
          return rel === state.pendingDelete.rel ? state.pendingDelete : { ...state.pendingDelete, rel, name: baseName(rel) };
        })()
      : null,
    pendingTabClose: state.pendingTabClose ? remapPath(state.pendingTabClose, oldRel, newRel) : null,
    pendingReveal: state.pendingReveal
      ? { ...state.pendingReveal, path: remapPath(state.pendingReveal.path, oldRel, newRel) }
      : null,
    searchResults: state.searchResults
      ? {
          ...state.searchResults,
          matches: state.searchResults.matches.map((match) => ({
            ...match,
            path: remapPath(match.path, oldRel, newRel),
          })),
        }
      : null,
    diagnostics: state.diagnostics
      ? {
          ...state.diagnostics,
          items: state.diagnostics.items.map((item) => ({
            ...item,
            path: remapPath(item.path, oldRel, newRel),
          })),
        }
      : null,
    allFiles: state.allFiles.map((path) => remapPath(path, oldRel, newRel)),
    gitStatus: remapGitStatus(state.gitStatus, oldRel, newRel),
    cleanDump: state.cleanDump ? { rel: remapPath(state.cleanDump.rel, oldRel, newRel) } : null,
    dataTools: state.dataTools ? { rel: remapPath(state.dataTools.rel, oldRel, newRel) } : null,
    toolResult: remapToolResult(state.toolResult, oldRel, newRel),
  };
}

interface DeleteReconciliation {
  patch: Partial<State>;
  preservedDirtyTabs: number;
}

export function reconcileDeleteState(state: State, rel: string): DeleteReconciliation {
  let preservedDirtyTabs = 0;
  const tabs: Tab[] = [];
  for (const tab of state.tabs) {
    const resourcePath = tabResourcePath(tab);
    if (resourcePath === null || !pathAtOrBelow(resourcePath, rel)) {
      tabs.push(tab);
    } else if (isEditableDirtyTab(tab)) {
      // The user may have typed after confirming while the bridge deletion was
      // in flight. Keep that only in-memory copy as a recreatable draft.
      preservedDirtyTabs++;
      tabs.push({ ...tab, revision: "", staleOnDisk: true, staleRevision: undefined, saveRequestToken: undefined });
    }
  }
  const retainedPaths = new Set(tabs.map((tab) => tab.path));
  const activePath = state.activePath && retainedPaths.has(state.activePath)
    ? state.activePath
    : (tabs[tabs.length - 1]?.path ?? null);
  const childrenByPath = removeRecordPathKeys(state.childrenByPath, rel);
  for (const [path, entries] of Object.entries(childrenByPath)) {
    childrenByPath[path] = entries.filter((entry) => !pathAtOrBelow(entry.path, rel));
  }
  return {
    preservedDirtyTabs,
    patch: {
      tabs,
      activePath,
      selectedPath: state.selectedPath && pathAtOrBelow(state.selectedPath, rel) ? dirOf(rel) : state.selectedPath,
      childrenByPath,
      expanded: removeRecordPathKeys(state.expanded, rel),
      loadingPath: removeRecordPathKeys(state.loadingPath, rel),
      fileMenu: state.fileMenu && pathAtOrBelow(state.fileMenu.rel, rel) ? null : state.fileMenu,
      pendingFileOp:
        state.pendingFileOp && pathAtOrBelow(state.pendingFileOp.targetRel, rel) ? null : state.pendingFileOp,
      pendingDelete:
        state.pendingDelete && pathAtOrBelow(state.pendingDelete.rel, rel) ? null : state.pendingDelete,
      pendingTabClose:
        state.pendingTabClose && !retainedPaths.has(state.pendingTabClose) ? null : state.pendingTabClose,
      pendingTabCloseAttemptToken:
        state.pendingTabClose && !retainedPaths.has(state.pendingTabClose) ? null : state.pendingTabCloseAttemptToken,
      pendingTabCloseSaving:
        state.pendingTabClose && !retainedPaths.has(state.pendingTabClose) ? false : state.pendingTabCloseSaving,
      pendingReveal:
        state.pendingReveal && pathAtOrBelow(state.pendingReveal.path, rel) && !retainedPaths.has(state.pendingReveal.path)
          ? null
          : state.pendingReveal,
      searchResults: state.searchResults
        ? {
            ...state.searchResults,
            matches: state.searchResults.matches.filter((match) => !pathAtOrBelow(match.path, rel)),
          }
        : null,
      diagnostics: state.diagnostics
        ? {
            ...state.diagnostics,
            items: state.diagnostics.items.filter((item) => !pathAtOrBelow(item.path, rel)),
          }
        : null,
      allFiles: state.allFiles.filter((path) => !pathAtOrBelow(path, rel)),
      gitStatus: filterDeletedGitStatus(state.gitStatus, rel),
      cleanDump: state.cleanDump && pathAtOrBelow(state.cleanDump.rel, rel) ? null : state.cleanDump,
      dataTools: state.dataTools && pathAtOrBelow(state.dataTools.rel, rel) ? null : state.dataTools,
      toolResult: deleteToolResult(state.toolResult, rel),
    },
  };
}

export function getSaveTarget(state: State, workspaceInstanceId: number, path: string, tabInstanceId: number): Tab | undefined {
  if (state.workspaceInstanceId !== workspaceInstanceId || state.workspaceTransitioning) return undefined;
  return state.tabs.find((tab) => tab.path === path && tab.instanceId === tabInstanceId);
}

export function isCurrentGitWorkspace(state: State, workspaceInstanceId: number): boolean {
  return canReportWorkspaceDiagnostic(state, workspaceInstanceId);
}

export function canReportWorkspaceDiagnostic(state: State, workspaceInstanceId: number): boolean {
  return state.workspaceInstanceId === workspaceInstanceId && state.isOpen && !state.workspaceTransitioning;
}

export function reportCancellationFailure(
  getState: () => State,
  workspaceInstanceId: number,
  operation: "Agent" | "Assistant request",
  error: unknown,
): void {
  const state = getState();
  if (!canReportWorkspaceDiagnostic(state, workspaceInstanceId)) return;
  state.setStatus(`${operation} cancellation failed: ${errMessage(error)}`, "error");
}

export function unavailableGitStatus(message: string): GitStatus {
  return { available: false, branch: "", head: "", aheadBehind: "", staged: [], unstaged: [], message } as GitStatus;
}

export function gitMutationError(label: string, outcome: GitMutationOutcome<unknown>): string {
  const messages: string[] = [];
  if (outcome.mutationError) messages.push(`${label} failed: ${errMessage(outcome.mutationError)}`);
  if (outcome.refreshError) messages.push(`Git status refresh failed: ${errMessage(outcome.refreshError)}`);
  return messages.join(" ");
}

export const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));
