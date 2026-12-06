import type { StateCreator } from "zustand";
import { Workspace, Settings, Agent, Watcher, Shell, errMessage, type Entry } from "../../api/services";
import { watchRecovery } from "../../lib/workspace/watchRecovery";
import {
  nextWorkspaceInstanceId,
  enqueueWorkspaceTransition,
  enqueueWatchOperation,
  latestDirectoryLoadAttempts,
  claimDirectoryLoad,
  latestSettingsMutation,
  claimSettingsMutation,
  enqueueSettingsMutation,
} from "../operations";
import { loadAuthoritativeSettingsState, applyUIFont } from "../settingsState";
import { tabResourcePath, isUnsavedResourceTab, canReportWorkspaceDiagnostic } from "../reconcile";
import type { State } from "../storeTypes";

export interface WorkspaceSlice {
  // workspace
  workspaceInstanceId: number;
  workspaceTransitioning: boolean;
  root: string;
  wsName: string;
  isOpen: boolean;
  recents: string[];
  // file tree (lazy): "" key is the root
  childrenByPath: Record<string, Entry[]>;
  expanded: Record<string, boolean>;
  loadingPath: Record<string, boolean>;
  selectedPath: string | null;
  appReady: boolean; // backend init() has finished — used to dismiss the boot splash
  // actions — workspace/tree
  init: () => Promise<void>;
  pickAndOpen: () => Promise<void>;
  openWorkspace: (path: string) => Promise<void>;
  closeWorkspace: () => void;
  loadChildren: (path: string) => Promise<void>;
  toggleDir: (path: string) => Promise<void>;
  refreshTree: () => Promise<void>;
  syncWatches: () => Promise<boolean>;
}

let watchSyncAttemptCounter = 0;
let latestWatchSyncAttempt = 0;

export const createWorkspaceSlice: StateCreator<State, [], [], WorkspaceSlice> = (set, get) => ({
  workspaceInstanceId: 0,
  workspaceTransitioning: false,
  root: "",
  wsName: "",
  isOpen: false,
  recents: [],
  childrenByPath: {},
  expanded: {},
  loadingPath: {},
  selectedPath: null,
  appReady: false,

  init: async () => {
    try {
      const loaded = await loadAuthoritativeSettingsState();
      const s = loaded.settings;
      set({
        settings: s,
        settingsError: loaded.settingsError,
        llmAPIKeyStatus: loaded.llmAPIKeyStatus,
        llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
        llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
        recents: s.recentWorkspaces ?? [],
      });
      if (loaded.settingsError) get().setStatus(loaded.settingsError, "error");
      applyUIFont(s.uiFontSize);
      void get().loadModels(true); // populate the model list on startup (silent if provider is down)
      if (s.lastWorkspace) {
        try {
          await get().openWorkspace(s.lastWorkspace);
        } catch {
          /* last workspace gone — show welcome */
        }
      }
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    } finally {
      // Signal the boot splash that startup is done (settings loaded and, if
      // there was a last workspace, its tree opened) so it can fade out.
      set({ appReady: true });
    }
  },

  pickAndOpen: async () => {
    try {
      const dir = await Shell.SelectFolder();
      if (dir) await get().openWorkspace(dir);
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    }
  },

  openWorkspace: async (path: string) => {
    const before = get();
		if (before.tabs.some(isUnsavedResourceTab)) {
			get().setStatus("Save or explicitly discard all unsaved editor and large-file changes before switching workspaces.", "error");
			return;
		}
    const fallbackRoot = before.root;
    const fallbackWasOpen = before.isOpen;
    const transitionId = nextWorkspaceInstanceId();

    // Invalidate every operation that captured the previous workspace before
    // awaiting any bridge call. Keep the editor buffers until the latest Open
    // succeeds so a failed folder selection cannot discard unsaved work.
    set({
      workspaceInstanceId: transitionId,
      workspaceTransitioning: true,
      gitBusy: false,
      loadingPath: {},
      fileMenu: null,
      pendingFileOp: null,
      pendingDelete: null,
    });
    get().cancelChat();
    const isCurrent = () => {
      const st = get();
      return st.workspaceInstanceId === transitionId && st.workspaceTransitioning;
    };

    let opened: { info: Awaited<ReturnType<typeof Workspace.Open>> } | null;
    let backendOpenAttempted = false;
    let transitionToken: string | null = null;
    try {
      opened = await enqueueWorkspaceTransition(async () => {
        // Coalesce queued A -> B -> C requests: only the latest intent that has
        // not started its backend mutation is allowed to run.
        if (!isCurrent()) return null;
        // Begin is a backend shutdown/admission barrier. A timeout means old Agent work
        // may still reference the current root, so propagate it and abort the
        // workspace transition instead of opening the new root underneath it.
        transitionToken = await Agent.BeginWorkspaceTransition();
        if (!isCurrent()) return null;

        try {
          // Watcher state is process-global just like the workspace root. Stop
          // it inside the same serialized transition and do not mutate the root
          // unless shutdown was acknowledged.
          await enqueueWatchOperation(() => Watcher.Watch([]));
        } catch (watchError) {
          // A newer queued transition owns the still-active Agent barrier and
          // will retry watcher shutdown before its own root mutation.
          if (!isCurrent()) return null;
          try {
            await Agent.AbortWorkspaceTransition(transitionToken);
            transitionToken = null;
          } catch {
            // The outer recovery path retries settlement and reports a combined
            // failure if the barrier cannot be released.
          }
          throw watchError;
        }
        if (!isCurrent()) return null;

        backendOpenAttempted = true;
        const info = await Workspace.Open(path);
        if (!isCurrent()) return null;

        // RememberWorkspace is deliberately not awaited while this Agent/root
        // barrier is held. A slow settings call must not strand workspace
        // admission after the backend root has already changed.
        await Agent.EndWorkspaceTransition(transitionToken);
        transitionToken = null;
        if (!isCurrent()) {
          // End is the irreversible backend transcript commit. If a newer
          // workspace intent won while this bridge call was in flight, its UI
          // still contains the old chat but its subsequent Begin can only
          // snapshot the now-empty backend session. Clear that stale renderer
          // transcript before handing the transition queue to the newer owner.
          set({ chat: [], agentPlan: [] });
          return null;
        }
        return { info };
      });
    } catch (openError) {
      // A newer request owns recovery and final state.
      if (!isCurrent()) return;

      // Reset failed before any backend root mutation. Leave the current root
      // untouched: attempting even a redundant Open(fallbackRoot) while the old
      // Agent is still draining would violate the shutdown barrier we just
      // enforced.
      if (!backendOpenAttempted) {
        let transitionFailure: unknown = openError;
        if (transitionToken) {
          try {
            await Agent.AbortWorkspaceTransition(transitionToken);
            transitionToken = null;
          } catch (settlementError) {
            transitionFailure = new Error(
              `${errMessage(openError)}; workspace transition rollback failed: ${errMessage(settlementError)}`,
            );
          }
        }
        if (!isCurrent()) return;
        set({ workspaceTransitioning: false, loadingPath: {} });
        get().syncWatches();
        throw transitionFailure;
      }

      let restoreError: unknown = null;
      try {
        await enqueueWorkspaceTransition(async () => {
          if (!isCurrent()) return;
          if (fallbackWasOpen && fallbackRoot) {
            await Workspace.Open(fallbackRoot);
          } else {
            await Workspace.Close();
          }
        });
      } catch (error) {
        restoreError = error;
      }

      if (!isCurrent()) return;
      let endSettlementSucceeded = false;
      if (transitionToken) {
        try {
          if (restoreError) {
            await Agent.EndWorkspaceTransition(transitionToken);
            endSettlementSucceeded = true;
          } else {
            await Agent.AbortWorkspaceTransition(transitionToken);
          }
          transitionToken = null;
        } catch (error) {
          restoreError ??= error;
        }
      }
      if (!isCurrent()) {
        if (endSettlementSucceeded) set({ chat: [], agentPlan: [] });
        return;
      }

      if (restoreError) {
        // The old buffers remain in memory, but do not claim they are attached
        // to a backend root that could not be restored.
        set({
          workspaceTransitioning: false,
          root: "",
          wsName: "",
          isOpen: false,
          childrenByPath: {},
          expanded: {},
          loadingPath: {},
          selectedPath: null,
          chat: [],
          agentPlan: [],
        });
        get().setStatus(`Could not restore the previous workspace: ${errMessage(restoreError)}`, "error");
      } else {
        set({ workspaceTransitioning: false, loadingPath: {} });
        get().syncWatches();
      }
      throw openError;
    }

    if (!opened || !isCurrent()) return;
    const { info } = opened;
    const rememberSettingsToken = claimSettingsMutation();
    void enqueueSettingsMutation(() => Settings.RememberWorkspace(info.root)).then(
      (settings) => {
        if (rememberSettingsToken !== latestSettingsMutation) return;
        set({ settings, recents: settings.recentWorkspaces ?? [] });
      },
      async (error) => {
        let durableDiagnostic = "";
        try {
          durableDiagnostic = (await Settings.LoadError()).trim();
        } catch {
          // The mutation error still remains actionable when the separate
          // diagnostic binding is unavailable.
        }
        if (durableDiagnostic) {
          set({ settingsError: durableDiagnostic });
          get().setStatus(durableDiagnostic, "error");
        } else if (rememberSettingsToken === latestSettingsMutation) {
          get().setStatus(`Could not remember workspace: ${errMessage(error)}`, "error");
        }
      },
    );
    set({
      workspaceTransitioning: false,
      root: info.root,
      wsName: info.name,
      isOpen: true,
      childrenByPath: {},
      expanded: { "": true },
      loadingPath: {},
      selectedPath: null,
      tabs: [],
      activePath: null,
      gitStatus: null,
      gitBusy: false,
      chat: [],
      agentPlan: [],
      pendingTabClose: null,
      pendingTabCloseAttemptToken: null,
      pendingTabCloseSaving: false,
      fileMenu: null,
      pendingFileOp: null,
      pendingDelete: null,
      activeDbId: null,
      dbTables: [],
      dbTablesLoading: false,
      dbSql: {},
      searchQuery: "",
      searchResults: null,
      searching: false,
      pendingReveal: null,
      diagnostics: null,
      loadingDiagnostics: false,
      jobs: [],
      artifacts: [],
      artifactsError: null,
      allFiles: [],
      allFilesError: null,
      loadingAllFiles: false,
      toolResult: null,
      toolBusy: false,
      cleanDump: null,
      dataTools: null,
      paletteOpen: false,
    });
    get().syncWatches();
    await get().loadChildren("");
    if (get().workspaceInstanceId !== transitionId || get().workspaceTransitioning) return;
    void get().loadGitStatus();
    void get().runDiagnostics();
    void get().loadArtifacts();
  },

  closeWorkspace: () => {
		if (get().tabs.some(isUnsavedResourceTab)) {
			get().setStatus("Save or explicitly discard all unsaved editor and large-file changes before closing the workspace.", "error");
			return;
		}
    // Claim transition ordering synchronously. A later Open/Close intent gets a
    // newer identity and cannot be closed by this older request after reset
    // finishes waiting.
    const transitionId = nextWorkspaceInstanceId();
    set({ workspaceInstanceId: transitionId, workspaceTransitioning: true, gitBusy: false, loadingPath: {} });
    // Cancel any in-flight LLM/agent run and close backend admission before a
    // queued root mutation can begin.
    get().cancelChat();
    void enqueueWorkspaceTransition(async () => {
      let transitionToken: string | null = null;
      let backendCloseSucceeded = false;
      const isCurrent = () => {
        const state = get();
        return state.workspaceInstanceId === transitionId && state.workspaceTransitioning;
      };
      try {
        if (!isCurrent()) return;
        transitionToken = await Agent.BeginWorkspaceTransition();
        // A stale successful Begin intentionally leaves its barrier in place.
        // The newer queued transition supersedes it before touching the root,
        // avoiding an admission gap between serialized transition intents.
        if (!isCurrent()) return;
        // Watcher shutdown and root closure are one ordered lifecycle change.
        // A rejected stop keeps the old root attached and enters recovery.
        await enqueueWatchOperation(() => Watcher.Watch([]));
        if (!isCurrent()) return;
        await Workspace.Close();
        backendCloseSucceeded = true;
        if (!isCurrent()) return;
        set({
          workspaceInstanceId: transitionId,
          workspaceTransitioning: true,
          root: "",
          wsName: "",
          isOpen: false,
          childrenByPath: {},
          expanded: {},
          tabs: [],
          activePath: null,
          selectedPath: null,
          gitStatus: null,
          gitBusy: false,
          loadingPath: {},
          // Clear per-workspace assistant / db-session / search / diagnostics / index
          // state so a newly opened workspace can't inherit the previous one's data.
          chat: [],
          agentPlan: [],
          pendingTabClose: null,
          pendingTabCloseAttemptToken: null,
          pendingTabCloseSaving: false,
          activeDbId: null,
          dbTables: [],
          dbTablesLoading: false,
          dbSql: {},
          fileMenu: null,
          pendingFileOp: null,
          pendingDelete: null,
          searchQuery: "",
          searchResults: null,
          searching: false,
          pendingReveal: null,
          diagnostics: null,
          loadingDiagnostics: false,
          jobs: [],
          artifacts: [],
          artifactsError: null,
          allFiles: [],
          allFilesError: null,
          loadingAllFiles: false,
          toolResult: null,
          toolBusy: false,
          cleanDump: null,
          dataTools: null,
          paletteOpen: false,
        });
        await Agent.EndWorkspaceTransition(transitionToken);
        transitionToken = null;
        if (isCurrent()) set({ workspaceTransitioning: false });
      } catch (error) {
        if (!isCurrent()) return;
        // Keep the current workspace attached when Begin or Close fails, and
        // release Agent admission for this latest, settled transition owner.
        let settlementFailed = false;
        if (transitionToken) {
          if (backendCloseSucceeded) {
            // The old root is already gone. Never restore its transcript by
            // aborting the transition; retry the forward-only settlement and
            // clear chat if bridge delivery remains ambiguous.
            try {
              await Agent.EndWorkspaceTransition(transitionToken);
              transitionToken = null;
            } catch {
              settlementFailed = true;
            }
          } else {
            try {
              await Agent.AbortWorkspaceTransition(transitionToken);
            } catch {
              settlementFailed = true;
            }
          }
        }
        if (!isCurrent()) {
          if (backendCloseSucceeded) set({ chat: [], agentPlan: [] });
          return;
        }
        if (settlementFailed) set({ chat: [], agentPlan: [] });
        set({ workspaceTransitioning: false });
        get().syncWatches();
        get().setStatus(errMessage(error), "error");
      }
    });
  },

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
    const open = !get().expanded[path];
    set((st) => ({ expanded: { ...st.expanded, [path]: open }, selectedPath: path }));
    if (open && !get().childrenByPath[path]) {
      await get().loadChildren(path);
    }
  },

  refreshTree: async () => {
    if (get().workspaceTransitioning) return;
    const loaded = Object.keys(get().childrenByPath);
    // Reload the expanded directories concurrently rather than serially.
    await Promise.all(loaded.map((p) => get().loadChildren(p)));
    void get().loadGitStatus();
  },

  syncWatches: () => {
    const st = get();
    if (st.workspaceTransitioning || !st.isOpen) return Promise.resolve(false);
    const workspaceInstanceId = st.workspaceInstanceId;
    const attempt = ++watchSyncAttemptCounter;
    latestWatchSyncAttempt = attempt;
    const files = [
      ...new Set(
        st.tabs
          .filter((tab) => tab.kind === "file" || tab.kind === "table")
          .map(tabResourcePath)
          .filter((path): path is string => path !== null),
      ),
    ];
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
