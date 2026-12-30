import type { StateCreator, StoreApi } from "zustand";
import { Workspace, Settings, Agent, BigFile, Watcher, Shell, errMessage, type RetainedEdit } from "../../api/services";
import {
  nextWorkspaceInstanceId,
  stopWorkspaceScans,
  enqueueWorkspaceTransition,
  enqueueWatchOperation,
  latestSettingsMutation,
  claimSettingsMutation,
  enqueueSettingsMutation,
} from "../operations";
import { loadAuthoritativeSettingsState, applyUIFont } from "../settingsState";
import { isUnsavedResourceTab } from "../reconcile";
import type { State } from "../storeTypes";
import { sessionWarnings } from "../sessionReview";

// Drop feedback from the folder we left, preserving durable settings errors
// and any newer diagnostic reported while the bridge call was pending.
function statusAfterChange(previous: State["status"], state: State) {
  return state.status !== previous || state.status?.message === state.settingsError ? state.status : null;
}

export interface WorkspaceSlice {
  // workspace
  workspaceInstanceId: number;
  workspaceTransitioning: boolean;
  workspaceTrusted: boolean;
  trustRequestId: string | null;
  requestWorkspaceTrust: () => void;
  finishWorkspaceTrust: (requestId: string, root: string, trusted: boolean) => void;
  root: string;
  wsName: string;
  isOpen: boolean;
  recents: string[];
  appReady: boolean; // settings initialization has settled
  retainedEdits: RetainedEdit[];
  retainedEditsError: string;
  checkRetainedEdits: () => Promise<void>;
  restoringWorkspace: string | null;
  // actions — workspace
  init: () => Promise<void>;
  terminalSessionId: string | null;
  folderReview: { path: string | null; workspaceInstanceId: number } | null;
  requestFolderChange: (path: string | null) => Promise<void>;
  pickAndOpen: () => Promise<void>;
  openWorkspace: (path: string, reattachRoot?: string) => Promise<void>;
  closeWorkspace: () => void;
}

function rememberWorkspace(root: string, set: StoreApi<State>["setState"], get: () => State) {
  const rememberSettingsToken = claimSettingsMutation();
  void enqueueSettingsMutation(() => Settings.RememberWorkspace(root)).then(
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
}

let trustAttempt = 0;
let pendingRestore: ReturnType<typeof Workspace.Restore> | null = null;

async function openFolder(path: string, restoring: boolean) {
  if (!restoring) return Workspace.Open(path);
  const call = Workspace.Restore(path);
  pendingRestore = call;
  try {
    return await call;
  } finally {
    if (pendingRestore === call) pendingRestore = null;
  }
}

async function checkRootAfterFailure(expected: string): Promise<string | null> {
  try {
    const actual = await Workspace.Current();
    return (actual.isOpen ? actual.root : "") === expected
      ? null
      : "The backend switched folders before this request could finish. Open a folder to continue.";
  } catch (error) {
    return `Could not verify the active folder. ${errMessage(error)}`;
  }
}

const detachedWorkspace: Partial<State> = {
  agentStopping: false,
  workspaceTrusted: false, root: "", wsName: "", isOpen: false, childrenByPath: {}, expanded: {},
  loadingPath: {}, selectedPath: null, chat: [], taskId: "", pausedTasks: [], agentPlan: [], gitStatus: null, gitReviewRequired: false, gitBusy: false,
};

export const createWorkspaceSlice: StateCreator<State, [], [], WorkspaceSlice> = (set, get) => ({
  workspaceInstanceId: 0,
  workspaceTransitioning: false,
  workspaceTrusted: false,
  trustRequestId: null,
  root: "",
  wsName: "",
  isOpen: false,
  recents: [],
  appReady: false,
  retainedEdits: [],
  retainedEditsError: "",
  checkRetainedEdits: async () => {
    try {
      // One identity per document, including React remounts. The host returns
      // the same retained set on retry without detaching current viewers.
      const edits = await BigFile.AttachRenderer(String(performance.timeOrigin));
      set({ retainedEdits: edits, retainedEditsError: "" });
    } catch (error) {
      set({ retainedEditsError: errMessage(error) });
    }
  },
  restoringWorkspace: null,

  requestWorkspaceTrust: () => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning || state.workspaceTrusted || state.trustRequestId) return;
    set({ trustRequestId: `${state.workspaceInstanceId}-${++trustAttempt}` });
  },

  finishWorkspaceTrust: (requestId, root, trusted) => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning || state.trustRequestId !== requestId || state.root !== root) return;
    set({ trustRequestId: null, workspaceTrusted: trusted });
    if (trusted) void get().loadGitStatus();
  },

  init: async () => {
    const workspaceInstanceId = get().workspaceInstanceId;
    const recovery = get().checkRetainedEdits();
    let lastWorkspace = "";
    try {
      const loaded = await loadAuthoritativeSettingsState();
      const s = loaded.settings;
      set({
        ...loaded,
        recents: s.recentWorkspaces ?? [],
      });
      if (loaded.settingsError) get().setStatus(loaded.settingsError, "error");
      applyUIFont(s.uiFontSize);
      if (!loaded.settingsError) void get().loadModels(true);
      lastWorkspace = s.lastWorkspace;
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    }
    await recovery;
    set({ appReady: true });
    try {
      // On renderer reload the host's already open folder has priority over
      // the persisted recent folder, which may not have finished saving.
      const hosted = await Workspace.Current();
      const current = get();
      const reattachRoot = hosted.isOpen ? hosted.root : undefined;
      const path = reattachRoot || lastWorkspace;
      if (path && current.workspaceInstanceId === workspaceInstanceId && !current.isOpen && !current.restoringWorkspace) {
        set({ restoringWorkspace: reattachRoot ? null : path });
        if (current.status?.kind !== "error") current.setStatus(`Reopening ${path}…`, "info");
        const restoring = current.openWorkspace(path, reattachRoot);
        const restoreId = get().workspaceInstanceId;
        const ownsRestore = () => get().workspaceInstanceId === restoreId;
        void restoring.catch((error) => {
          if (ownsRestore()) get().setStatus(`Could not reopen ${path}. ${errMessage(error)}`, "error");
        }).finally(() => {
          if (ownsRestore()) set({ restoringWorkspace: null });
        });
      }
    } catch (e) {
      if (get().workspaceInstanceId === workspaceInstanceId) {
        get().setStatus(`Could not check the current folder. ${errMessage(e)}`, "error");
      }
    }
  },

  terminalSessionId: null,
  folderReview: null,
  requestFolderChange: async (path) => {
    const state = get();
    if ((state.workspaceTransitioning && !state.restoringWorkspace) || state.saveCopyBusy || state.taskSwitching || state.folderReview) return;
    if (state.draftRecoveryPending.length || state.draftRecoveryWorking) {
      state.setStatus("Review the recovery drafts before leaving this folder.", "info");
      return;
    }
    if (state.tabs.some(isUnsavedResourceTab)) {
      state.setStatus("Save or discard your edits before leaving this folder.", "error");
      return;
    }
    if (state.isOpen && sessionWarnings(state).length) {
      set({ folderReview: { path, workspaceInstanceId: state.workspaceInstanceId } });
      return;
    }
    if (state.restoringWorkspace) {
      void pendingRestore?.cancel();
      set({ restoringWorkspace: null });
      state.dismissStatus();
    }
    if (path === null) state.closeWorkspace();
    else await state.openWorkspace(path);
  },

  pickAndOpen: async () => {
    try {
      const dir = await Shell.SelectFolder();
      if (dir) await get().requestFolderChange(dir);
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    }
  },

  openWorkspace: async (path: string, reattachRoot) => {
    const before = get();
    if (before.taskSwitching || before.saveCopyBusy || before.draftRecoveryPending.length || before.draftRecoveryWorking) return;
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
      ...stopWorkspaceScans(),
      artifactReview: null,
      workspaceInstanceId: transitionId,
      pendingSaveCopy: null, saveCopyBusy: false, folderReview: null,
      workspaceTransitioning: true,
      clearChatReviewOpen: false,
      sidebarDrawerOpen: false,
      trustRequestId: null,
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

        // Watcher state is process-global just like the workspace root. Stop
        // it inside the transition before changing the root.
        await enqueueWatchOperation(() => Watcher.Watch([]));
        if (!isCurrent()) return null;
        if (get().tabs.some(isUnsavedResourceTab)) throw new Error("New edits need to be saved before switching folders.");

        backendOpenAttempted = true;
        const info = await openFolder(path, get().restoringWorkspace === path);
        if (!isCurrent()) return null;
        if (get().tabs.some(isUnsavedResourceTab)) throw new Error("New edits need to be saved before switching folders.");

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
          set({ chat: [], chatDraft: "", pausedTasks: [], taskId: "", agentPlan: [] });
          return null;
        }
        if (get().tabs.some(isUnsavedResourceTab)) {
          set({ chat: [], chatDraft: "", pausedTasks: [], taskId: "", agentPlan: [] });
          throw new Error("New edits need to be saved before switching folders.");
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
        const mismatch = await checkRootAfterFailure(reattachRoot ?? (fallbackWasOpen ? fallbackRoot : ""));
        if (!isCurrent()) return;
        if (mismatch) {
          set({ ...detachedWorkspace, workspaceTransitioning: false });
          throw new Error(`${errMessage(transitionFailure)}. ${mismatch}`, { cause: openError });
        }
        set({ workspaceTransitioning: false, loadingPath: {} });
        get().syncWatches();
        throw transitionFailure;
      }

      let restoreError: unknown = null;
      let keptRoot = false;
      try {
        await enqueueWorkspaceTransition(async () => {
          if (!isCurrent()) return;
          if (reattachRoot) {
            const mismatch = await checkRootAfterFailure(reattachRoot);
            if (mismatch) throw new Error(mismatch);
          } else if (fallbackWasOpen && fallbackRoot) {
            // Opening an unchanged root would revoke trust and orphan the
            // Agent's prior transcript and rollback generation.
            const hosted = await Workspace.Current();
            if (!isCurrent()) return;
            if (hosted.isOpen && hosted.root === fallbackRoot) {
              keptRoot = true;
              return;
            }
            const restored = await Workspace.Open(fallbackRoot);
            if (restored.root !== fallbackRoot) throw new Error("The previous folder now resolves to another location.");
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
        if (endSettlementSucceeded) set({ chat: [], chatDraft: "", pausedTasks: [], taskId: "", agentPlan: [] });
        return;
      }

      if (restoreError) {
        // The old buffers remain in memory, but do not claim they are attached
        // to a backend root that could not be restored.
        set({ ...detachedWorkspace, workspaceTransitioning: false });
        get().setStatus(`Could not restore the previous workspace: ${errMessage(restoreError)}`, "error");
      } else {
        // Reopening the previous root creates a new backend generation.
        set({ workspaceTransitioning: false, loadingPath: {}, ...(!keptRoot && { workspaceTrusted: false, gitStatus: null }) });
        get().syncWatches();
      }
      throw openError;
    }

    if (!opened || !isCurrent()) return;
    const { info } = opened;
    rememberWorkspace(info.root, set, get);
    set({
      status: statusAfterChange(before.status, get()),
      workspaceTransitioning: false,
      restoringWorkspace: null,
      workspaceTrusted: false,
      trustRequestId: null,
      root: info.root,
      wsName: info.name,
      isOpen: true,
      agentMode: false,
      agentStopping: false,
      // A reset started in the previous folder may still be resolving.
      conversationResetting: false,
      conversationResetAttempt: get().conversationResetAttempt + 1,
      chatDraft: "",
      childrenByPath: {},
      expanded: { "": true },
      loadingPath: {},
      selectedPath: null,
      tabs: [],
      activePath: null,
      gitStatus: null, gitReviewRequired: false,
      gitBusy: false,
      chat: [],
      taskId: "",
      pausedTasks: [],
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
      dbGeneratedSql: {},
      dbHistory: {},
      dbQueries: {},
      dbTablesError: "",
      searchQuery: "",
      searchResults: null,
      searchError: null,
      searchStale: false,
      searchContentStale: false,
      searching: false,
      pendingReveal: null,
      diagnostics: null,
      diagnosticsError: null,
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
    void get().runDiagnostics();
    void get().loadArtifacts();
  },

  closeWorkspace: () => {
    if (get().taskSwitching || get().saveCopyBusy || get().draftRecoveryPending.length || get().draftRecoveryWorking) return;
    if (get().tabs.some(isUnsavedResourceTab)) {
      get().setStatus("Save or explicitly discard all unsaved editor and large-file changes before closing the workspace.", "error");
      return;
    }
    // Claim transition ordering synchronously. A later Open/Close intent gets a
    // newer identity and cannot be closed by this older request after reset
    // finishes waiting.
    const transitionId = nextWorkspaceInstanceId();
    const fallbackRoot = get().isOpen ? get().root : "";
    const previousStatus = get().status;
    set({
      ...stopWorkspaceScans(),
      artifactReview: null,
      workspaceInstanceId: transitionId, workspaceTransitioning: true, clearChatReviewOpen: false,
      pendingSaveCopy: null, saveCopyBusy: false, folderReview: null,
      sidebarDrawerOpen: false,
      trustRequestId: null, gitBusy: false, loadingPath: {},
    });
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
        if (get().tabs.some(isUnsavedResourceTab)) throw new Error("New edits need to be saved before closing the folder.");
        await Workspace.Close();
        backendCloseSucceeded = true;
        if (!isCurrent()) return;
        if (get().tabs.some(isUnsavedResourceTab)) {
          const restored = await Workspace.Open(fallbackRoot);
          if (restored.root !== fallbackRoot) throw new Error("The previous folder now resolves to another location.");
          backendCloseSucceeded = false;
          if (!isCurrent()) return;
          set({ workspaceTrusted: false, gitStatus: null });
          throw new Error("New edits need to be saved before closing the folder.");
        }
        rememberWorkspace("", set, get);
        set({
          status: statusAfterChange(previousStatus, get()),
          workspaceInstanceId: transitionId,
          workspaceTransitioning: true,
          workspaceTrusted: false,
          root: "",
          wsName: "",
          isOpen: false,
          childrenByPath: {},
          expanded: {},
          tabs: [],
          activePath: null,
          selectedPath: null,
          gitStatus: null, gitReviewRequired: false,
          gitBusy: false,
          loadingPath: {},
          // Clear per-workspace assistant / db-session / search / diagnostics / index
          // state so a newly opened workspace can't inherit the previous one's data.
          agentMode: false,
          agentStopping: false,
          conversationResetting: false,
          conversationResetAttempt: get().conversationResetAttempt + 1,
          chatDraft: "",
          chat: [],
          taskId: "",
          pausedTasks: [],
          agentPlan: [],
          pendingTabClose: null,
          pendingTabCloseAttemptToken: null,
          pendingTabCloseSaving: false,
          activeDbId: null,
          dbTables: [],
          dbTablesLoading: false,
          dbSql: {},
          dbGeneratedSql: {},
          dbHistory: {},
          dbQueries: {},
          dbTablesError: "",
          fileMenu: null,
          pendingFileOp: null,
          pendingDelete: null,
          searchQuery: "",
          searchResults: null,
          searchError: null,
          searchStale: false,
          searchContentStale: false,
          searching: false,
          pendingReveal: null,
          diagnostics: null,
          diagnosticsError: null,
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
          if (backendCloseSucceeded) set({ chat: [], chatDraft: "", pausedTasks: [], taskId: "", agentPlan: [] });
          return;
        }
        if (settlementFailed) set({ chat: [], chatDraft: "", pausedTasks: [], taskId: "", agentPlan: [] });
        const mismatch = backendCloseSucceeded && !get().isOpen ? null : await checkRootAfterFailure(fallbackRoot);
        if (!isCurrent()) return;
        if (mismatch) {
          set({ ...detachedWorkspace, workspaceTransitioning: false });
          get().setStatus(`${errMessage(error)}. ${mismatch}`, "error");
          return;
        }
        set({ workspaceTransitioning: false });
        get().syncWatches();
        get().setStatus(errMessage(error), "error");
      }
    });
  },
});
