import type { StateCreator } from "zustand";
import { Workspace, BigFile, errMessage } from "../../api/services";
import { readEditorFile } from "../../lib/workspace/readEditorFile";
import { languageForPath, isTabular } from "../../lib/workspace/lang";
import {
  nextCloseAttemptToken,
  nextTabInstanceId,
  workspaceFileStateGeneration,
  recordFileStateMutation,
  recordFileContentMutation,
  workspacePathStateGeneration,
  pathStructureChangedSince,
  pathChangedSince,
  enqueueTabSave,
  hasActiveFileMutation,
} from "../operations";
import { dirOf, isUnsavedResourceTab } from "../reconcile";
import type { Tab, State } from "../storeTypes";

const fileReloads = new Map<string, { generation: number; removed: boolean; completion: Promise<void> }>();

async function reloadObservedFile(
  path: string,
  requestedTab: Tab,
  workspaceInstanceId: number,
  generation: number,
  pathGeneration: number,
  removed: boolean,
  allowSettledSnapshot: () => boolean,
  set: (update: (state: State) => Partial<State>) => void,
) {
  const update = (apply: (tab: Tab) => Tab) => set((state) => {
    if (state.workspaceInstanceId !== workspaceInstanceId || state.workspaceTransitioning ||
      pathStructureChangedSince(pathGeneration, path) || (!allowSettledSnapshot() && pathChangedSince(generation, path))) return {};
    const current = state.tabs.find((tab) => tab.path === path && tab.instanceId === requestedTab.instanceId);
    if (!current || current.revision !== requestedTab.revision || current.saveRequestToken !== requestedTab.saveRequestToken ||
      current.sourceVersion !== requestedTab.sourceVersion) return {};
    const next = apply(current);
    return next === current ? {} : { tabs: state.tabs.map((tab) => tab === current ? next : tab) };
  });

  if (requestedTab.kind === "table" || requestedTab.forceLargeFileViewer) {
    update((tab) => ({ ...tab, sourceVersion: (tab.sourceVersion ?? 0) + 1 }));
    return;
  }
  try {
    const file = await readEditorFile(path, requestedTab.encoding);
    update((tab) => {
      if (file.revision === tab.revision) {
        return tab.staleOnDisk ? { ...tab, staleOnDisk: false, staleRevision: undefined, missingOnDisk: false } : tab;
      }
      if (isUnsavedResourceTab(tab)) return { ...tab, staleOnDisk: true, staleRevision: file.revision, missingOnDisk: false };
      return {
        ...tab,
        content: file.content,
        savedContent: file.content,
        revision: file.revision,
        binary: file.binary,
        tooLarge: file.tooLarge,
        encoding: file.encoding,
        staleOnDisk: false,
        staleRevision: undefined,
        missingOnDisk: false,
        sourceVersion: (tab.sourceVersion ?? 0) + 1,
      };
    });
  } catch {
    update((tab) => ({ ...tab, staleOnDisk: true, staleRevision: undefined, missingOnDisk: removed || tab.missingOnDisk }));
  }
}

export interface EditorSlice {
  // editor
  tabs: Tab[];
  activePath: string | null;
  // tab close confirmation (set when closing a tab with unsaved edits)
  pendingTabClose: string | null;
  pendingTabCloseAttemptToken: number | null;
  pendingTabCloseSaving: boolean;
  pendingTabCloseError: string | null;
  // actions — editor
  openFile: (path: string, name: string) => Promise<void>;
  setActive: (path: string) => void;
  closeTab: (path: string) => void;
  requestCloseTab: (path: string) => void;
  setLargeFileState: (
    path: string,
    state: { sessionId?: string; revision?: string; dirty?: boolean },
  ) => void;
  confirmCloseTab: (save: boolean) => Promise<void>;
  cancelCloseTab: () => void;
  reloadIfChanged: (path: string, removed?: boolean) => Promise<void>;
  openTableInViewer: (path: string) => void;
  reopenWithEncoding: (path: string, encoding: string) => Promise<void>;
  reloadTab: (path: string) => Promise<void>;
  openDiskDiff: (path: string) => Promise<void>;
}

export const createEditorSlice: StateCreator<State, [], [], EditorSlice> = (set, get) => ({
  tabs: [],
  activePath: null,
  pendingTabClose: null,
  pendingTabCloseAttemptToken: null,
  pendingTabCloseSaving: false,
  pendingTabCloseError: null,

  openFile: async (path: string, name: string) => {
    const requestState = get();
    if (!requestState.isOpen || requestState.workspaceTransitioning) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    set({ selectedPath: path, activePane: "workspace", sidebarDrawerOpen: false });
    const existing = requestState.tabs.find((t) => t.path === path);
    if (existing) {
      set({ activePath: path });
      return;
    }
    // appendTab adds the tab only if one for this path doesn't already exist.
    // It's the commit-time dedup guard: two rapid opens of the same file can
    // both pass the check above before either's set() runs (the ReadFile await
    // below widens that window for big files), which previously created two tabs
    // with the same path — duplicate React keys that render "doubled" and resist
    // closing.
    const appendTab = (tab: Tab) =>
      set((st) => {
        if (
          st.workspaceInstanceId !== workspaceInstanceId ||
          st.workspaceTransitioning ||
          pathChangedSince(fileGeneration, path)
        ) {
          return {};
        }
        const active = st.selectedPath === path ? { activePath: path } : {};
        return st.tabs.some((t) => t.path === path) ? active : { tabs: [...st.tabs, tab], ...active };
      });

    // Tabular files open in the analytics grid (TableView fetches by rel).
    if (isTabular(path)) {
      appendTab({
        instanceId: nextTabInstanceId(),
        path,
        name,
        kind: "table",
        language: "",
        content: "",
        savedContent: "",
        revision: "",
        binary: false,
        tooLarge: false,
        rel: path,
      });
      void get().syncWatches();
      return;
    }
    try {
      const fc = await Workspace.ReadFile(path);
      appendTab({
        instanceId: nextTabInstanceId(),
        path,
        name,
        kind: "file",
        language: languageForPath(path),
        content: fc.content,
        savedContent: fc.content,
        revision: fc.revision,
        binary: fc.binary,
        tooLarge: fc.tooLarge,
        encoding: fc.encoding,
      });
      if (get().workspaceInstanceId !== workspaceInstanceId || get().workspaceTransitioning) return;
      get().syncWatches();
    } catch (e) {
      const st = get();
      if (st.workspaceInstanceId === workspaceInstanceId && !st.workspaceTransitioning) get().setStatus(errMessage(e), "error");
    }
  },

  reloadIfChanged: async (path: string, removed = false) => {
    const requestState = get();
    if (requestState.workspaceTransitioning) return;
    const requestTab = requestState.tabs.find(
      (tab) => (tab.kind === "file" && tab.path === path) || (tab.kind === "table" && tab.rel === path),
    );
    if (!requestTab) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const generation = removed ? recordFileStateMutation(path) : recordFileContentMutation(path);
    const key = `${workspaceInstanceId}:${requestTab.instanceId}:${path}`;
    const existing = fileReloads.get(key);
    if (existing) {
      existing.generation = generation;
      existing.removed = removed;
      return existing.completion;
    }

    // Coalesce bursts and settle short races, but never starve a continuously
    // changing file. Completed snapshots remain protected by revisioned saves.
    const reload = { generation, removed, completion: Promise.resolve() };
    reload.completion = Promise.resolve().then(async () => {
      try {
        let observedGeneration: number;
        let retries = 0;
        const startedAt = Date.now();
        let reportedBusyFile = false;
        do {
          observedGeneration = reload.generation;
          const current = get();
          const tab = current.tabs.find((item) => item.path === path && item.instanceId === requestTab.instanceId);
          if (!tab || current.workspaceInstanceId !== workspaceInstanceId || current.workspaceTransitioning) return;
          const allowSettledSnapshot = () => retries >= 2 || Date.now() - startedAt >= 1000;
          await reloadObservedFile(path, tab, workspaceInstanceId, observedGeneration,
            workspacePathStateGeneration, reload.removed, allowSettledSnapshot, set);
          if (observedGeneration !== reload.generation) {
            if (allowSettledSnapshot() && !reportedBusyFile && get().workspaceInstanceId === workspaceInstanceId) {
              get().setStatus("This file keeps changing. Showing completed reads; saves still check the disk revision.", "info");
              reportedBusyFile = true;
            }
            await new Promise<void>((resolve) => setTimeout(resolve, Math.min(1000, 250 * 2 ** Math.min(retries, 2))));
            retries++;
          }
        } while (observedGeneration !== reload.generation);
        if (get().workspaceInstanceId === workspaceInstanceId) void get().loadChildren(dirOf(path));
      } finally {
        fileReloads.delete(key);
      }
    });
    fileReloads.set(key, reload);
    return reload.completion;
  },

  openDiskDiff: async (path) => {
    const requested = get();
    const tab = requested.tabs.find((item) => item.path === path);
    if (!tab || tab.kind !== "file" || tab.recovery || tab.binary || tab.tooLarge || requested.workspaceTransitioning) return;
    try {
      const disk = await readEditorFile(path, tab.encoding);
      const state = get();
      const current = state.tabs.find((item) => item.instanceId === tab.instanceId && item.path === path);
      if (state.workspaceInstanceId !== requested.workspaceInstanceId || state.workspaceTransitioning || !current) return;
      if (disk.binary || disk.tooLarge) {
        state.setStatus("The current disk file cannot be compared as text.", "error");
        return;
      }
      const diffPath = `diff:disk:${path}`;
      const existing = state.tabs.find((item) => item.path === diffPath);
      const diff: Tab = {
        instanceId: existing?.instanceId ?? nextTabInstanceId(),
        path: diffPath, rel: path, name: `${tab.name} (disk → draft)`, kind: "diff", language: tab.language,
        content: "", savedContent: "", revision: "", binary: false, tooLarge: false,
        diffOld: disk.content, diffNew: current.content,
      };
      set({ tabs: existing ? state.tabs.map((item) => item === existing ? diff : item) : [...state.tabs, diff], activePath: diffPath });
      state.showWorkspace();
    } catch (error) {
      if (get().workspaceInstanceId === requested.workspaceInstanceId && !get().workspaceTransitioning) {
        get().setStatus(`Could not read the disk version: ${errMessage(error)}`, "error");
      }
    }
  },

  openTableInViewer: (path) => {
    set((state) => {
      if (!state.isOpen || state.workspaceTransitioning || state.activePath !== path || !/\.(csv|tsv)$/i.test(path)) return {};
      const tab = state.tabs.find((item) => item.path === path && item.kind === "table" && item.rel === path);
      if (!tab) return {};
      // Replace this grid only. Its cleanup releases the matching table reader.
      const viewer: Tab = {
        ...tab, instanceId: nextTabInstanceId(), kind: "file", rel: undefined,
        language: languageForPath(path), tooLarge: true, forceLargeFileViewer: true,
      };
      return { tabs: state.tabs.map((item) => item === tab ? viewer : item) };
    });
  },

  reopenWithEncoding: async (path, encoding) => {
    const initial = get();
    const { workspaceInstanceId } = initial;
    const tab = initial.tabs.find((item) => item.path === path);
    if (!tab || tab.kind !== "file" || tab.recovery || tab.binary || tab.tooLarge || initial.workspaceTransitioning) return;
    if (tab.content !== tab.savedContent || tab.staleOnDisk) {
      initial.setStatus("Keep a copy of any edits and reload the disk version before choosing its encoding.", "error");
      return;
    }

    const current = () => {
      const state = get();
      return state.workspaceInstanceId === workspaceInstanceId && !state.workspaceTransitioning &&
        !hasActiveFileMutation(workspaceInstanceId, path) && state.tabs.includes(tab);
    };
    await enqueueTabSave(workspaceInstanceId, path, async () => {
      if (!current()) return;
      try {
        const result = await Workspace.ReadFileWithEncoding(path, encoding);
        if (!current()) return;
        if (result.revision !== tab.revision || result.tooLarge || result.binary || result.encoding !== encoding) {
          get().setStatus("The file changed on disk. Reload it before choosing the encoding.", "error");
          return;
        }
        // A new model keeps Undo from restoring text decoded under the old code page.
        const reopened: Tab = {
          ...tab, instanceId: nextTabInstanceId(), encoding, content: result.content, savedContent: result.content,
          sourceVersion: (tab.sourceVersion ?? 0) + 1,
        };
        set((state) => ({ tabs: state.tabs.map((item) => item === tab ? reopened : item) }));
        get().setStatus("Reopened without saving. Check the text before converting to a different encoding.", "info");
      } catch (reason) {
        if (current()) get().setStatus(errMessage(reason), "error");
      }
    });
  },

  reloadTab: async (path: string) => {
    const requestState = get();
    if (requestState.workspaceTransitioning) return;
    const requestTab = requestState.tabs.find((t) => t.path === path && t.kind === "file" && !t.recovery);
    if (!requestTab) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const tabInstanceId = requestTab.instanceId;
    const requestedContent = requestTab.content;
    const requestedSavedContent = requestTab.savedContent;
    const fileGeneration = workspaceFileStateGeneration;
    try {
      const fc = await readEditorFile(path, requestTab.encoding);
      let applied = false;
      let changedDuringReload = false;
      set((st) => {
        if (st.workspaceInstanceId !== workspaceInstanceId || st.workspaceTransitioning) return {};
        return {
          tabs: st.tabs.map((t) => {
            if (t.path !== path || t.instanceId !== tabInstanceId) return t;
            if (t.content !== requestedContent || t.savedContent !== requestedSavedContent ||
              t.revision !== requestTab.revision || pathChangedSince(fileGeneration, path)) {
              changedDuringReload = true;
              return t;
            }
            applied = true;
            return {
              ...t,
              content: fc.content,
              savedContent: fc.content,
              revision: fc.revision,
              binary: fc.binary,
              tooLarge: t.forceLargeFileViewer || fc.tooLarge,
              encoding: fc.encoding,
              staleOnDisk: false,
              staleRevision: undefined,
              missingOnDisk: false,
              sourceVersion: (t.sourceVersion ?? 0) + 1,
            };
          }),
        };
      });
      if (!applied && changedDuringReload) {
        get().setStatus("Reload was cancelled because the editor changed while the disk version was loading.", "error");
      }
    } catch (e) {
      const st = get();
      if (st.workspaceInstanceId === workspaceInstanceId && !st.workspaceTransitioning) get().setStatus(errMessage(e), "error");
    }
  },

  setActive: (path: string) => set({ activePath: path, selectedPath: path, activePane: "workspace", sidebarDrawerOpen: false }),

  closeTab: (path: string) => {
    const { tabs, activePath } = get();
    const idx = tabs.findIndex((t) => t.path === path);
    if (idx < 0) return;
    const next = tabs.filter((t) => t.path !== path);
    let newActive = activePath;
    if (activePath === path) {
      newActive = next.length ? next[Math.min(idx, next.length - 1)].path : null;
    }
    set({ tabs: next, activePath: newActive });
    get().syncWatches();
  },

  requestCloseTab: (path: string) => {
    const tab = get().tabs.find((t) => t.path === path);
    const dirty = !!tab && isUnsavedResourceTab(tab);
    if (dirty) {
      set({
        pendingTabClose: path,
        pendingTabCloseAttemptToken: nextCloseAttemptToken(),
        pendingTabCloseSaving: false,
        pendingTabCloseError: null,
      });
    } else {
      get().closeTab(path);
    }
  },

  setLargeFileState: (path, state) => {
    set((current) => ({
      retainedEdits: state.sessionId
        ? current.retainedEdits.filter((edit) => edit.fileId !== state.sessionId)
        : current.retainedEdits,
      tabs: current.tabs.map((tab) =>
        tab.path === path && tab.kind === "file" && (tab.tooLarge || tab.binary || tab.forceLargeFileViewer)
          ? {
              ...tab,
              largeFileSessionId: state.sessionId ?? tab.largeFileSessionId,
              largeFileRevision: state.revision ?? tab.largeFileRevision,
              largeFileDirty: state.dirty ?? tab.largeFileDirty,
            }
          : tab,
      ),
    }));
  },

  confirmCloseTab: async (save: boolean) => {
    const { pendingTabClose: path, pendingTabCloseAttemptToken: attemptToken, pendingTabCloseSaving } = get();
    if (!path || attemptToken == null) return;
    if (pendingTabCloseSaving) return;
    const requestedTab = get().tabs.find((tab) => tab.path === path);
    if (requestedTab?.largeFileDirty) {
      if (save) {
        get().setStatus("Save a copy of the staged large-file edits from the editor, then close the tab.", "error");
        return;
      }
      if (!requestedTab.largeFileSessionId || !requestedTab.largeFileRevision) {
        const message = "The large-file session is unavailable. The staged edits were not discarded.";
        set({ pendingTabCloseError: message });
        get().setStatus(message, "error");
        return;
      }
      set({ pendingTabCloseSaving: true, pendingTabCloseError: null });
      try {
        await BigFile.DiscardEdits(requestedTab.largeFileSessionId, requestedTab.largeFileRevision);
      } catch (error) {
        const current = get();
        if (current.pendingTabClose === path && current.pendingTabCloseAttemptToken === attemptToken) {
          const message = `Could not discard staged edits: ${errMessage(error)}`;
          set({ pendingTabCloseSaving: false, pendingTabCloseError: message });
          get().setStatus(message, "error");
        }
        return;
      }
      // The backend discard is authoritative even if an outer workspace action
      // invalidated this close attempt while it was in flight. Reconcile only
      // the exact tab/session instance that initiated it; a reopened tab with
      // the same path must retain its own state.
      set((state) => ({
        tabs: state.tabs.map((tab) =>
          tab.instanceId === requestedTab.instanceId &&
          tab.largeFileSessionId === requestedTab.largeFileSessionId && tab.largeFileRevision === requestedTab.largeFileRevision
            ? { ...tab, largeFileDirty: false }
            : tab,
        ),
      }));
      const current = get();
      if (current.pendingTabClose !== path || current.pendingTabCloseAttemptToken !== attemptToken) return;
      set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false });
      get().closeTab(path);
      return;
    }

    if (!save) {
      set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false });
      get().closeTab(path);
      return;
    }

    set({ pendingTabCloseSaving: true, pendingTabCloseError: null });
    const result = await get().saveTab(path);

    // Cancelling the dialog while the bridge call is in flight must not turn
    // into a close when that older request eventually finishes.
    const pendingClose = get();
    if (pendingClose.pendingTabClose !== path || pendingClose.pendingTabCloseAttemptToken !== attemptToken) return;

    const tab = get().tabs.find((t) => t.path === path);
    const fullySaved = !!tab && tab.instanceId === requestedTab?.instanceId && !isUnsavedResourceTab(tab);
    if (result.ok && fullySaved) {
      set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false });
      get().closeTab(path);
      return;
    }

    // A conflict/failure or a newer edit keeps the dialog and the only
    // in-memory copy open so the user can retry or cancel deliberately.
    set({
      pendingTabCloseSaving: false,
      pendingTabCloseError: result.ok ? "New changes still need to be saved." : result.message || "Couldn’t save this file.",
    });
  },

  cancelCloseTab: () => {
    // A destructive save/discard has crossed the backend boundary. Keep its
    // attempt token and modal ownership until it settles so Escape/backdrop
    // cannot strand renderer state halfway through reconciliation.
    if (get().pendingTabCloseSaving) return;
    set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false, pendingTabCloseError: null });
  },
});
