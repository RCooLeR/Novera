import type { StateCreator } from "zustand";
import { Workspace, errMessage, type Entry } from "../../api/services";
import { validateFileName } from "../../lib/workspace/validate";
import {
  workspaceFileStateGeneration,
  enqueueFileOperation,
  recordFileStateMutation,
  claimFileMutationPath,
  invalidateDirectoryLoads,
  waitForTabSaves,
} from "../operations";
import {
  dirOf,
  isEditableDirtyTab,
  affectedTabs,
  knownRenameDestination,
  reconcileRenameState,
  reconcileDeleteState,
  canReportWorkspaceDiagnostic,
} from "../reconcile";
import type { FileMenu, PendingFileOp, PendingDelete, State } from "../storeTypes";

export interface FileOpsSlice {
  // explorer file operations
  fileMenu: FileMenu | null;
  pendingFileOp: PendingFileOp | null;
  submittingFileOp: PendingFileOp | null;
  fileOpError: { op: PendingFileOp; message: string } | null;
  pendingDelete: PendingDelete | null;
  // actions — explorer file operations
  openFileMenu: (m: FileMenu) => void;
  closeFileMenu: () => void;
  startNewFile: (parentRel: string) => void;
  startNewFolder: (parentRel: string) => void;
  startRename: (rel: string, name: string) => void;
  submitFileOp: (value: string) => Promise<void>;
  cancelFileOp: () => void;
  requestDelete: (rel: string, name: string, isDir: boolean) => Promise<void>;
  confirmDelete: () => Promise<void>;
  cancelDelete: () => void;
}

export const createFileOpsSlice: StateCreator<State, [], [], FileOpsSlice> = (set, get) => ({
  fileMenu: null,
  pendingFileOp: null,
  submittingFileOp: null,
  fileOpError: null,
  pendingDelete: null,

  openFileMenu: (m: FileMenu) => set({ fileMenu: m }),
  closeFileMenu: () => set({ fileMenu: null }),

  startNewFile: (parentRel: string) =>
    set((st) => st.submittingFileOp ? {} : { pendingFileOp: { type: "newFile", targetRel: parentRel, initial: "", title: "New File" }, fileMenu: null, fileOpError: null }),
  startNewFolder: (parentRel: string) =>
    set((st) => st.submittingFileOp ? {} : { pendingFileOp: { type: "newFolder", targetRel: parentRel, initial: "", title: "New Folder" }, fileMenu: null, fileOpError: null }),
  startRename: (rel: string, name: string) =>
    set((st) => st.submittingFileOp ? {} : { pendingFileOp: { type: "rename", targetRel: rel, initial: name, title: "Rename" }, fileMenu: null, fileOpError: null }),
  cancelFileOp: () => set((st) => st.submittingFileOp ? {} : { pendingFileOp: null, fileOpError: null }),

  submitFileOp: async (name: string) => {
    const requested = get();
    const op = requested.pendingFileOp;
    if (!op || requested.submittingFileOp) return;
    if (!requested.isOpen || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const requestedFileGeneration = workspaceFileStateGeneration;
    const finish = () => set((st) => st.pendingFileOp === op ? { pendingFileOp: null, fileOpError: null } : {});
    const showError = (message: string) => {
      set((st) => st.pendingFileOp === op ? { fileOpError: { op, message } } : {});
      get().setStatus(message, "error");
    };
    // Defense in depth (the modal also validates): reject path separators,
    // traversal, and OS-reserved names before they reach the filesystem.
    const invalid = validateFileName(name);
    if (invalid) {
      showError(invalid);
      return;
    }
    set({ submittingFileOp: op, fileOpError: null });
    try {
      if (op.type === "rename") {
        const parent = dirOf(op.targetRel);
        const newRel = parent ? `${parent}/${name}` : name;
        if (newRel === op.targetRel) {
          finish();
          return;
        }
        if (knownRenameDestination(requested, op.targetRel, newRel)) {
          showError(`${newRel} already exists. Choose a different name.`);
          return;
        }
        if (affectedTabs(requested, op.targetRel).some((tab) => tab.kind === "file" && (tab.tooLarge || tab.binary))) {
          showError("Close affected large-file views before renaming this path.");
          return;
        }

        const releaseMutation = claimFileMutationPath(workspaceInstanceId, op.targetRel);
        try {
          await enqueueFileOperation(async () => {
            const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
            if (!isCurrent()) return;
            if (workspaceFileStateGeneration !== requestedFileGeneration) {
              showError("The workspace files changed before rename started. Try again.");
              return;
            }
            const beforeRename = get();
            if (knownRenameDestination(beforeRename, op.targetRel, newRel)) {
              showError(`${newRel} already exists. Choose a different name.`);
              return;
            }
            if (affectedTabs(beforeRename, op.targetRel).some((tab) => tab.kind === "file" && (tab.tooLarge || tab.binary))) {
              showError("Close affected large-file views before renaming this path.");
              return;
            }

            await waitForTabSaves(workspaceInstanceId, op.targetRel);
            if (!isCurrent()) return;
            if (workspaceFileStateGeneration !== requestedFileGeneration) {
              showError("The workspace files changed before rename started. Try again.");
              return;
            }

            try {
              await Workspace.Rename(op.targetRel, newRel);
              if (!isCurrent()) return;
              finish();
              invalidateDirectoryLoads(workspaceInstanceId, op.targetRel);
              recordFileStateMutation(op.targetRel, newRel);
              set((state) =>
                canReportWorkspaceDiagnostic(state, workspaceInstanceId)
                  ? reconcileRenameState(state, op.targetRel, newRel)
                  : {},
              );
            } catch (renameError) {
              if (!isCurrent()) return;
              let entries: Entry[] | null = null;
              try {
                entries = await Workspace.ListDir(parent);
              } catch {
                // Preserve the original mutation diagnostic below.
              }
              if (!isCurrent()) return;
              if (entries) {
                set((state) => ({ childrenByPath: { ...state.childrenByPath, [parent]: entries as Entry[] } }));
                const oldPresent = entries.some((entry) => entry.path === op.targetRel);
                const newPresent = entries.some((entry) => entry.path === newRel);
                if (!oldPresent && newPresent) {
                  finish();
                  invalidateDirectoryLoads(workspaceInstanceId, op.targetRel);
                  recordFileStateMutation(op.targetRel, newRel);
                  set((state) => reconcileRenameState(state, op.targetRel, newRel));
                  get().syncWatches();
                  void get().loadGitStatus();
                  get().setStatus(`Rename completed, but confirmation failed: ${errMessage(renameError)}`, "error");
                  return;
                }
              }
              showError(errMessage(renameError));
              return;
            }

            get().syncWatches();
            await get().loadChildren(parent);
            void get().loadGitStatus();
          });
        } finally {
          releaseMutation();
        }
        return;
      }

      const rel = op.targetRel ? `${op.targetRel}/${name}` : name;
      await enqueueFileOperation(async () => {
        const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
        if (!isCurrent()) return;
        if (workspaceFileStateGeneration !== requestedFileGeneration) {
          showError("The workspace files changed before creation started. Try again.");
          return;
        }
        if (op.type === "newFile") await Workspace.CreateFile(rel);
        else await Workspace.CreateDir(rel);
        if (!isCurrent()) return;
        finish();
        recordFileStateMutation(rel);
        set((state) => ({ expanded: { ...state.expanded, [op.targetRel]: true } }));
        await get().loadChildren(op.targetRel);
        if (op.type === "newFile") await get().openFile(rel, name);
        void get().loadGitStatus();
      });
    } catch (e) {
      if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
      showError(errMessage(e));
      // The op may have failed because the entry was already moved/removed
      // outside Novera — reconcile the affected directory so the tree isn't left
      // showing a stale entry.
      void get().loadChildren(op.type === "rename" ? dirOf(op.targetRel) : op.targetRel);
    } finally {
      set((st) => st.submittingFileOp === op ? { submittingFileOp: null } : {});
    }
  },

  requestDelete: async (rel, name, isDir) => {
    const state = get();
    if (!state.isOpen || state.workspaceTransitioning || state.pendingDelete) return;
    const pending = { rel, name, isDir, review: "" };
    const isCurrent = () =>
      get().pendingDelete === pending && canReportWorkspaceDiagnostic(get(), state.workspaceInstanceId);
    set({ pendingDelete: pending, fileMenu: null });
    try {
      const review = await Workspace.PrepareDelete(rel, isDir);
      if (!isCurrent()) return;
      if (!review) throw new Error("Could not verify the item selected for deletion.");
      set({ pendingDelete: { ...pending, review } });
    } catch (error) {
      if (!isCurrent()) return;
      set({ pendingDelete: null });
      get().setStatus(errMessage(error), "error");
      void get().loadChildren(dirOf(rel));
    }
  },
  cancelDelete: () => set({ pendingDelete: null }),
  confirmDelete: async () => {
    const requested = get();
    const pd = requested.pendingDelete;
    if (!pd?.review) return;
    set({ pendingDelete: null });
    if (!requested.isOpen || requested.workspaceTransitioning) return;
    const affected = affectedTabs(requested, pd.rel);
    if (affected.some(isEditableDirtyTab)) {
      get().setStatus("Save or close affected unsaved editors before deleting this path.", "error");
      return;
    }
    if (affected.some((tab) => tab.kind === "file" && (tab.tooLarge || tab.binary))) {
      get().setStatus("Close affected large-file views before deleting this path.", "error");
      return;
    }
    const workspaceInstanceId = requested.workspaceInstanceId;
    const requestedFileGeneration = workspaceFileStateGeneration;
    const releaseMutation = claimFileMutationPath(workspaceInstanceId, pd.rel);
    try {
      await enqueueFileOperation(async () => {
        const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
        if (!isCurrent()) return;
        if (workspaceFileStateGeneration !== requestedFileGeneration) {
          get().setStatus("The workspace files changed before deletion started. Retry from the refreshed tree.", "error");
          return;
        }
        await waitForTabSaves(workspaceInstanceId, pd.rel);
        if (!isCurrent() || workspaceFileStateGeneration !== requestedFileGeneration) return;
        const beforeDelete = affectedTabs(get(), pd.rel);
        if (beforeDelete.some(isEditableDirtyTab)) {
          get().setStatus("Deletion stopped because an affected editor now has unsaved changes.", "error");
          return;
        }
        if (beforeDelete.some((tab) => tab.kind === "file" && (tab.tooLarge || tab.binary))) {
          get().setStatus("Close affected large-file views before deleting this path.", "error");
          return;
        }

        const parent = dirOf(pd.rel);
        try {
          await Workspace.Delete(pd.rel, pd.review);
          if (!isCurrent()) return;
          invalidateDirectoryLoads(workspaceInstanceId, pd.rel);
          recordFileStateMutation(pd.rel);
          let preservedDirtyTabs = 0;
          set((state) => {
            if (!canReportWorkspaceDiagnostic(state, workspaceInstanceId)) return {};
            const reconciled = reconcileDeleteState(state, pd.rel);
            preservedDirtyTabs = reconciled.preservedDirtyTabs;
            return reconciled.patch;
          });
          if (preservedDirtyTabs > 0) {
            get().setStatus(
              "Delete completed. Edits made during deletion were kept as unsaved drafts. Saving will recreate those files.",
              "error",
            );
          }
        } catch (deleteError) {
          if (!isCurrent()) return;
          let entries: Entry[] | null = null;
          try {
            entries = await Workspace.ListDir(parent);
          } catch {
            // Preserve the original mutation diagnostic below.
          }
          if (!isCurrent()) return;
          if (entries) {
            set((state) => ({ childrenByPath: { ...state.childrenByPath, [parent]: entries as Entry[] } }));
            if (!entries.some((entry) => entry.path === pd.rel)) {
              invalidateDirectoryLoads(workspaceInstanceId, pd.rel);
              recordFileStateMutation(pd.rel);
              let preservedDirtyTabs = 0;
              set((state) => {
                const reconciled = reconcileDeleteState(state, pd.rel);
                preservedDirtyTabs = reconciled.preservedDirtyTabs;
                return reconciled.patch;
              });
              get().syncWatches();
              void get().loadGitStatus();
              get().setStatus(
                preservedDirtyTabs > 0
                  ? `The item is missing after a delete error. ${errMessage(deleteError)} Edits made while it was running were kept as unsaved drafts.`
                  : `The item is missing after a delete error. ${errMessage(deleteError)}`,
                "error",
              );
              return;
            }
          }
          get().setStatus(errMessage(deleteError), "error");
          return;
        }

        get().syncWatches();
        await get().loadChildren(parent);
        void get().loadGitStatus();
      });
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
      // Reconcile in case the entry was already gone (stale tree node).
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) void get().loadChildren(dirOf(pd.rel));
    } finally {
      releaseMutation();
    }
  },
});
