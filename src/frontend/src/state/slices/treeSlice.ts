import type { StateCreator } from "zustand";
import { Workspace, Watcher, errMessage, type Entry } from "../../api/services";
import { ownPathValue } from "../../lib/workspace/pathRecord";
import { watchRecovery } from "../../lib/workspace/watchRecovery";
import { enqueueWatchOperation, latestDirectoryLoadAttempts, claimDirectoryLoad } from "../operations";
import { tabResourcePath, canReportWorkspaceDiagnostic } from "../reconcile";
import type { State } from "../storeTypes";

let watchSyncAttemptCounter = 0;
let latestWatchSyncAttempt = 0;

function watchedFiles(state: State) {
  const files = state.tabs
    .filter((tab) => tab.kind === "file" || tab.kind === "table")
    .map(tabResourcePath)
    .filter((path): path is string => path !== null);
  return [...new Set(files)];
}

export interface TreeSlice {
  // file tree (lazy): "" key is the root
  childrenByPath: Record<string, Entry[]>;
  expanded: Record<string, boolean>;
  loadingPath: Record<string, boolean>;
  selectedPath: string | null;
  loadChildren: (path: string) => Promise<void>;
  toggleDir: (path: string) => Promise<void>;
  refreshTree: () => Promise<void>;
  refreshWorkspaceFiles: () => void;
  syncWatches: () => Promise<boolean>;
  recoverWatches: () => Promise<boolean>;
}

export const createTreeSlice: StateCreator<State, [], [], TreeSlice> = (set, get) => ({
  childrenByPath: {},
  expanded: {},
  loadingPath: {},
  selectedPath: null,

  loadChildren: async (path: string) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!get().isOpen || get().workspaceTransitioning) return;
    const load = claimDirectoryLoad(workspaceInstanceId, path);
    const isCurrentLoad = (state: State) =>
      state.workspaceInstanceId === workspaceInstanceId &&
      !state.workspaceTransitioning &&
      latestDirectoryLoadAttempts.get(load.key) === load.attempt;
    set((st) =>
      isCurrentLoad(st)
        ? { loadingPath: { ...st.loadingPath, [path]: true } }
        : {},
    );
    try {
      const entries = await Workspace.ListDir(path);
      set((st) =>
        isCurrentLoad(st)
          ? { childrenByPath: { ...st.childrenByPath, [path]: entries } }
          : {},
      );
    } catch (e) {
      const st = get();
      if (isCurrentLoad(st)) get().setStatus(errMessage(e), "error");
    } finally {
      set((st) =>
        isCurrentLoad(st)
          ? { loadingPath: { ...st.loadingPath, [path]: false } }
          : {},
      );
      if (latestDirectoryLoadAttempts.get(load.key) === load.attempt) latestDirectoryLoadAttempts.delete(load.key);
    }
  },

  toggleDir: async (path: string) => {
    if (get().workspaceTransitioning) return;
    const open = !ownPathValue(get().expanded, path);
    set((st) => ({ expanded: { ...st.expanded, [path]: open }, selectedPath: path }));
    if (open && !ownPathValue(get().childrenByPath, path)) {
      await get().loadChildren(path);
    }
  },

  refreshTree: async () => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning) return;
    set({ allFiles: [], allFilesError: null });
    if (state.paletteOpen && state.paletteMode === "files") void state.loadAllFiles();
    const loaded = new Set(["", ...Object.keys(state.childrenByPath)]);
    // Reload the expanded directories concurrently rather than serially.
    await Promise.all(Array.from(loaded, (path) => state.loadChildren(path)));
    if (canReportWorkspaceDiagnostic(get(), state.workspaceInstanceId)) void state.loadGitStatus();
  },

  refreshWorkspaceFiles: () => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning) return;
    for (const tab of state.tabs) {
      if (tab.kind !== "file" && tab.kind !== "table") continue;
      const path = tabResourcePath(tab);
      if (path) void state.reloadIfChanged(path);
    }
    void state.refreshTree();
  },

  recoverWatches: async () => {
    const { workspaceInstanceId, syncWatches } = get();
    const recovered = await syncWatches();
    // Notifications may have been lost during the gap. Even a partial watch
    // failure must refresh clean buffers and flag changed or missing drafts.
    for (const path of watchedFiles(get())) {
      if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return false;
      await get().reloadIfChanged(path);
    }
    return recovered && canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
  },

  syncWatches: () => {
    const st = get();
    if (st.workspaceTransitioning || !st.isOpen) return Promise.resolve(false);
    const workspaceInstanceId = st.workspaceInstanceId;
    const attempt = ++watchSyncAttemptCounter;
    latestWatchSyncAttempt = attempt;
    const files = watchedFiles(st);
    return enqueueWatchOperation(async () => {
      if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return false;
      await Watcher.Watch(files);
      if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return false;
      watchRecovery.observeSyncSuccess();
      return true;
    }).catch((error) => {
      const current = get();
      if (canReportWorkspaceDiagnostic(current, workspaceInstanceId) && attempt === latestWatchSyncAttempt) {
        current.setStatus(`File watcher update failed: ${errMessage(error)}`, "error");
      }
      return false;
    });
  },
});
