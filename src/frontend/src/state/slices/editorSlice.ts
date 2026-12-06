import type { StateCreator } from "zustand";
import { Workspace, BigFile, errMessage } from "../../api/services";
import { languageForPath, isTabular } from "../../lib/workspace/lang";
import {
  nextCloseAttemptToken,
  nextTabInstanceId,
  workspaceFileStateGeneration,
  recordFileStateMutation,
  pathChangedSince,
} from "../operations";
import { dirOf, isUnsavedResourceTab } from "../reconcile";
import type { Tab, State } from "../storeTypes";

export interface EditorSlice {
  // editor
  tabs: Tab[];
  activePath: string | null;
  // tab close confirmation (set when closing a tab with unsaved edits)
  pendingTabClose: string | null;
  pendingTabCloseAttemptToken: number | null;
  pendingTabCloseSaving: boolean;
  // actions — editor
  openFile: (path: string, name: string) => Promise<void>;
  setActive: (path: string) => void;
  closeTab: (path: string) => void;
  requestCloseTab: (path: string) => void;
	setLargeFileState: (
		path: string,
		state: { sessionId?: string; dirty?: boolean },
	) => void;
  confirmCloseTab: (save: boolean) => Promise<void>;
  cancelCloseTab: () => void;
  reloadIfChanged: (path: string) => Promise<void>;
  reloadTab: (path: string) => Promise<void>;
}

export const createEditorSlice: StateCreator<State, [], [], EditorSlice> = (set, get) => ({
  tabs: [],
  activePath: null,
  pendingTabClose: null,
  pendingTabCloseAttemptToken: null,
  pendingTabCloseSaving: false,

  openFile: async (path: string, name: string) => {
    const requestState = get();
    if (!requestState.isOpen || requestState.workspaceTransitioning) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    set({ selectedPath: path });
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
        return st.tabs.some((t) => t.path === path) ? { activePath: path } : { tabs: [...st.tabs, tab], activePath: path };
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

  reloadIfChanged: async (path: string) => {
    const requestState = get();
    if (requestState.workspaceTransitioning) return;
    const requestTab = requestState.tabs.find(
      (tab) => (tab.kind === "file" && tab.path === path) || (tab.kind === "table" && tab.rel === path),
    );
    if (!requestTab) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const tabInstanceId = requestTab.instanceId;
    recordFileStateMutation(path);
    set((state) => {
      if (state.workspaceInstanceId !== workspaceInstanceId || state.workspaceTransitioning) return {};
      const invalidated = { allFiles: [], allFilesError: null, searchResults: null, diagnostics: null };
      if (requestTab.kind !== "table") return invalidated;
      return {
        ...invalidated,
        tabs: state.tabs.map((tab) =>
          tab.kind === "table" && tab.instanceId === tabInstanceId
            ? { ...tab, sourceVersion: (tab.sourceVersion ?? 0) + 1 }
            : tab,
        ),
      };
    });
    void get().loadChildren(dirOf(path));
    if (requestTab.kind === "table") return;
    try {
      const fc = await Workspace.ReadFile(path);
      // Re-read the tab from CURRENT state inside the updater: a save that landed
      // during the await above must win, otherwise it could be resurrected as
      // staleOnDisk against a pre-await snapshot.
      set((st) => {
        if (st.workspaceInstanceId !== workspaceInstanceId || st.workspaceTransitioning) return {};
        const tab = st.tabs.find((t) => t.path === path && t.kind === "file" && t.instanceId === tabInstanceId);
        if (!tab) return {}; // tab closed during the await
        if (fc.revision === tab.revision) {
          if (!tab.staleOnDisk) return {};
          return {
            tabs: st.tabs.map((t) =>
              t.instanceId === tabInstanceId ? { ...t, staleOnDisk: false, staleRevision: undefined } : t,
            ),
          };
        }
        if (isUnsavedResourceTab(tab)) {
          // Don't clobber unsaved edits — flag a conflict the user resolves.
          return {
            tabs: st.tabs.map((t) =>
              t.instanceId === tabInstanceId ? { ...t, staleOnDisk: true, staleRevision: fc.revision } : t,
            ),
          };
        }
        return {
          tabs: st.tabs.map((t) =>
            t.instanceId === tabInstanceId
              ? {
                  ...t,
                  content: fc.content,
                  savedContent: fc.content,
                  revision: fc.revision,
                  binary: fc.binary,
                  tooLarge: fc.tooLarge,
                  encoding: fc.encoding,
                  staleOnDisk: false,
                  staleRevision: undefined,
                  sourceVersion: (t.sourceVersion ?? 0) + 1,
                }
              : t,
          ),
        };
      });
    } catch {
      /* file removed or unreadable — leave the tab as-is */
    }
  },

  reloadTab: async (path: string) => {
    const requestState = get();
    if (requestState.workspaceTransitioning) return;
    const requestTab = requestState.tabs.find((t) => t.path === path && t.kind === "file");
    if (!requestTab) return;
    const workspaceInstanceId = requestState.workspaceInstanceId;
    const tabInstanceId = requestTab.instanceId;
    const requestedContent = requestTab.content;
    const requestedSavedContent = requestTab.savedContent;
    try {
      const fc = await Workspace.ReadFile(path);
      let applied = false;
      let changedDuringReload = false;
      set((st) => {
        if (st.workspaceInstanceId !== workspaceInstanceId || st.workspaceTransitioning) return {};
        return {
          tabs: st.tabs.map((t) => {
            if (t.path !== path || t.instanceId !== tabInstanceId) return t;
            if (t.content !== requestedContent || t.savedContent !== requestedSavedContent) {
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
              tooLarge: fc.tooLarge,
              encoding: fc.encoding,
              staleOnDisk: false,
              staleRevision: undefined,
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

  setActive: (path: string) => set({ activePath: path, selectedPath: path }),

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
      });
    } else {
      get().closeTab(path);
    }
  },

	setLargeFileState: (path, state) => {
		set((current) => ({
			tabs: current.tabs.map((tab) =>
				tab.path === path && tab.kind === "file" && tab.tooLarge
					? {
							...tab,
							largeFileSessionId: state.sessionId ?? tab.largeFileSessionId,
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
			if (!requestedTab.largeFileSessionId) {
				get().setStatus("The large-file session is unavailable; the staged edits were not discarded.", "error");
				return;
			}
			set({ pendingTabCloseSaving: true });
			try {
				await BigFile.DiscardEdits(requestedTab.largeFileSessionId);
			} catch (error) {
				const current = get();
				if (current.pendingTabClose === path && current.pendingTabCloseAttemptToken === attemptToken) {
					set({ pendingTabCloseSaving: false });
					get().setStatus(`Could not discard staged edits: ${errMessage(error)}`, "error");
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
					tab.largeFileSessionId === requestedTab.largeFileSessionId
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

    set({ pendingTabCloseSaving: true });
    const result = await get().saveTab(path);

    // Cancelling the dialog while the bridge call is in flight must not turn
    // into a close when that older request eventually finishes.
    const pendingClose = get();
    if (pendingClose.pendingTabClose !== path || pendingClose.pendingTabCloseAttemptToken !== attemptToken) return;

    const tab = get().tabs.find((t) => t.path === path);
    const fullySaved = !!tab && tab.content === tab.savedContent;
    if (result.ok && fullySaved) {
      set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false });
      get().closeTab(path);
      return;
    }

    // A conflict/failure or a newer edit keeps the dialog and the only
    // in-memory copy open so the user can retry or cancel deliberately.
    set({ pendingTabCloseSaving: false });
  },

  cancelCloseTab: () => {
    // A destructive save/discard has crossed the backend boundary. Keep its
    // attempt token and modal ownership until it settles so Escape/backdrop
    // cannot strand renderer state halfway through reconciliation.
    if (get().pendingTabCloseSaving) return;
    set({ pendingTabClose: null, pendingTabCloseAttemptToken: null, pendingTabCloseSaving: false });
  },
});
