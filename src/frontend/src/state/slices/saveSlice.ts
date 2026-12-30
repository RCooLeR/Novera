import type { StateCreator } from "zustand";
import { Workspace, errMessage, STALE_MARKER } from "../../api/services";
import { formatEditorForSave } from "../../features/editor/editorBridge";
import { unknownEncoding } from "../../lib/workspace/encodingChoices";
import { validateFileName } from "../../lib/workspace/validate";
import { languageForPath } from "../../lib/workspace/lang";
import { rememberBufferLineEnding } from "../../features/editor/bufferLineEnding";
import { lineEnding, type LineEnding } from "../../lib/workspace/lineEndings";
import type { TabSaveResult, Tab, State } from "../storeTypes";
import { nextSaveRequestToken, nextTabInstanceId, hasActiveFileMutation, enqueueTabSave, recordFileStateMutation } from "../operations";
import { baseName, dirOf, getSaveTarget, isUnsavedResourceTab } from "../reconcile";

type SaveCopyMode = "as" | "copy";
interface PendingSaveCopy { mode: SaveCopyMode; workspaceInstanceId: number; tab: Tab }

export interface SaveSlice {
  updateContent: (path: string, content: string, ending?: LineEnding | null) => void;
  saveActive: () => Promise<void>;
  saveAll: () => Promise<boolean>;
  saveTab: (path: string, recreateMissing?: boolean) => Promise<TabSaveResult>;
  recreateMissingTab: (path: string) => Promise<TabSaveResult>;
  overwriteStaleTab: (path: string) => Promise<TabSaveResult>;
  convertEncoding: (path: string, encoding: string) => Promise<TabSaveResult>;
  pendingSaveCopy: PendingSaveCopy | null;
  saveCopyBusy: boolean;
  requestSaveCopy: (mode: SaveCopyMode, path?: string) => void;
  cancelSaveCopy: () => void;
  saveCopyTo: (destination: string) => Promise<string | null>;
}

function isTextTab(tab: Tab | undefined): tab is Tab {
  return !!tab && tab.kind === "file" && !tab.binary && !tab.tooLarge;
}

export function validateSaveCopyPath(path: string): string {
  if (!path) return "Enter a destination within the workspace.";
  for (const part of path.split("/")) {
    const error = validateFileName(part);
    if (error) return error;
  }
  return "";
}

export const createSaveSlice: StateCreator<State, [], [], SaveSlice> = (set, get) => ({
  pendingSaveCopy: null,
  saveCopyBusy: false,

  updateContent: (path, content, ending) =>
    set((st) => st.workspaceTransitioning ? {} : ({ tabs: st.tabs.map((tab) => {
      if (tab.path !== path) return tab;
      const next = { ...tab, content };
      if (ending !== undefined) rememberBufferLineEnding(next, ending);
      return next;
    }) })),

  saveActive: async () => {
    const state = get();
    if (!state.activePath) return;
    if (state.tabs.find((tab) => tab.path === state.activePath)?.recovery) state.requestSaveCopy("as", state.activePath);
    else await state.saveTab(state.activePath);
  },

  saveAll: async () => {
    const requested = get();
    if (requested.workspaceTransitioning) return false;
    const drafts = requested.tabs.filter(isUnsavedResourceTab);
    let saved = 0;
    const warnings: string[] = [];
    for (const draft of drafts) {
      const current = getSaveTarget(get(), requested.workspaceInstanceId, draft.path, draft.instanceId);
      if (!isTextTab(current) || current.recovery || current.content !== draft.content || current.revision !== draft.revision || current.staleOnDisk) continue;
      const outcome = await get().saveTab(draft.path);
      if (outcome.ok) {
        saved++;
        if (outcome.warning) warnings.push(outcome.warning);
      }
    }
    const current = get();
    if (current.workspaceInstanceId !== requested.workspaceInstanceId || current.workspaceTransitioning) return false;
    const remaining = current.tabs.filter(isUnsavedResourceTab);
    if (remaining.length) {
      get().setStatus(`Saved ${saved} ${saved === 1 ? "file" : "files"}. Review ${remaining.map((tab) => tab.recovery ? tab.name : tab.path).join(", ")}.`, "error");
      return false;
    }
    const summary = saved === 0 ? "Everything is saved." : `Saved ${saved} ${saved === 1 ? "file" : "files"}.`;
    get().setStatus(warnings.length ? `${summary} ${warnings.join(" ")}` : summary, warnings.length ? "info" : "success");
    return true;
  },

  requestSaveCopy: (mode, path = get().activePath ?? "") => {
    const state = get();
    const tab = state.tabs.find((item) => item.path === path);
    if (state.workspaceTransitioning || state.saveCopyBusy || !isTextTab(tab)) return;
    set({ pendingSaveCopy: { mode, workspaceInstanceId: state.workspaceInstanceId, tab } });
  },

  cancelSaveCopy: () => set({ pendingSaveCopy: null }),

  saveCopyTo: async (destination) => {
    const { pendingSaveCopy: request, saveCopyBusy } = get();
    if (!request || saveCopyBusy) return "Wait for the current save to finish.";
    const { workspaceInstanceId, tab, mode } = request;
    const error = validateSaveCopyPath(destination);
    if (error) return error;
    if (destination === tab.path || get().tabs.some((item) => item.path === destination)) return "Choose a new destination.";
    const source = getSaveTarget(get(), workspaceInstanceId, tab.path, tab.instanceId);
    if (!source || source.content !== tab.content || source.revision !== tab.revision || source.encoding !== tab.encoding) {
      return "The source changed. Reopen Save As or Save Copy to review the latest draft.";
    }

    set({ saveCopyBusy: true });
    try {
      const result = await Workspace.WriteFile(destination, tab.content, "", tab.encoding ?? "");
      const state = get();
      if (state.workspaceInstanceId !== workspaceInstanceId || state.workspaceTransitioning) return null;
      recordFileStateMutation(destination);
      const current = getSaveTarget(state, workspaceInstanceId, tab.path, tab.instanceId);
      const attach = mode === "as" && current?.content === tab.content && current.revision === tab.revision &&
        current.encoding === tab.encoding && !state.tabs.some((item) => item.path === destination);
      if (attach) {
        const replacement: Tab = {
          instanceId: nextTabInstanceId(), path: destination, name: baseName(destination), kind: "file",
          language: languageForPath(destination), content: tab.content, savedContent: tab.content,
          revision: result.revision, binary: false, tooLarge: false, encoding: tab.encoding,
        };
        set((st) => ({
          tabs: st.tabs.map((item) => item.instanceId === tab.instanceId ? replacement : item),
          activePath: st.activePath === tab.path ? destination : st.activePath,
          selectedPath: st.selectedPath === tab.path ? destination : st.selectedPath,
        }));
        void get().syncWatches();
      }
      set({ allFiles: [], allFilesError: null, searchResults: null, diagnostics: null });
      void get().loadChildren(dirOf(destination));
      void get().loadGitStatus();
      const warning = result.warning;
      const label = attach ? `Saved as ${destination}` : `Saved a copy to ${destination}`;
      get().setStatus(warning ? `${label}. ${warning}` : label, warning ? "info" : "success");
      return null;
    } catch (e) {
      const message = errMessage(e);
      return message.toLowerCase().includes(STALE_MARKER) ? "The destination already exists. Choose another name." : message;
    } finally {
      // A hidden dialog still owns this write. A second save cannot start
      // until the first finishes, even if the user leaves the dialog.
      set({ saveCopyBusy: false });
    }
  },

  // Rewrite the file in a different on-disk encoding (e.g. UTF-16 -> UTF-8). The
  // text is unchanged; this is an explicit, immediate re-encode of the bytes.
  convertEncoding: (path: string, encoding: string) => {
    const enqueuedState = get();
    const enqueuedTab = enqueuedState.tabs.find((tab) => tab.path === path);
    if (!enqueuedTab || enqueuedTab.kind !== "file" || enqueuedTab.recovery || enqueuedTab.binary || enqueuedTab.tooLarge) {
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message: "File cannot be saved" });
    }
    const workspaceInstanceId = enqueuedState.workspaceInstanceId;
    const tabInstanceId = enqueuedTab.instanceId;
    if (hasActiveFileMutation(workspaceInstanceId, path)) {
      const message = "Wait for the file rename or delete to finish before saving.";
      get().setStatus(message, "error");
      return Promise.resolve<TabSaveResult>({
        ok: false,
        outcome: "unavailable",
        message,
      });
    }

    return enqueueTabSave(workspaceInstanceId, path, async () => {
      const tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
      if (!tab) {
        return { ok: false, outcome: "superseded", message: "Save target was replaced" };
      }
      if (tab.kind !== "file" || tab.binary || tab.tooLarge) {
        return { ok: false, outcome: "unavailable", message: "File cannot be saved" };
      }
      if (tab.encoding === unknownEncoding && encoding !== unknownEncoding) {
        const message = "Choose the source encoding in the status bar and check the text before converting.";
        get().setStatus(message, "error");
        return { ok: false, outcome: "unavailable", message };
      }
      if ((tab.encoding ?? "utf-8") === encoding) {
        return { ok: true, outcome: "unchanged", submittedContent: tab.savedContent };
      }

      const submittedContent = tab.content;
      const submittedRevision = tab.revision;
      const saveRequestToken = nextSaveRequestToken();
      set((st) => {
        if (st.workspaceInstanceId !== workspaceInstanceId) return {};
        return {
          tabs: st.tabs.map((t) =>
            t.path === path && t.instanceId === tabInstanceId ? { ...t, saveRequestToken } : t,
          ),
        };
      });
      try {
        const res = await Workspace.WriteFile(path, submittedContent, submittedRevision, encoding);
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message: "Save target was replaced" };
        }
        let applied = false;
        let newerEditsRemain = false;
        set((st) => {
          if (st.workspaceInstanceId !== workspaceInstanceId) return {};
          return {
            tabs: st.tabs.map((t) =>
              t.path === path &&
              t.instanceId === tabInstanceId &&
              t.revision === submittedRevision &&
              t.saveRequestToken === saveRequestToken
                ? (() => {
                    applied = true;
                    newerEditsRemain = t.content !== submittedContent;
                    return {
                      ...t,
                      encoding,
                      savedContent: submittedContent,
                      revision: res.revision,
                      staleOnDisk: false,
                      staleRevision: undefined,
                      missingOnDisk: false,
                    };
                  })()
                : t,
            ),
          };
        });
        if (!applied) {
          const message = `${tab.name} was saved, but the editor changed before the result was applied.`;
          if (getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) get().setStatus(message, "error");
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        const warning = res.warning;
        const label = newerEditsRemain ? `Saved ${tab.name} as ${encoding}; newer edits remain unsaved` : `Saved ${tab.name} as ${encoding}`;
        get().setStatus(warning ? `${label}. ${warning}` : label, warning ? "info" : "success");
        return { ok: true, outcome: "saved", submittedContent, warning };
      } catch (e) {
        const message = errMessage(e);
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        if (message.toLowerCase().includes(STALE_MARKER)) {
          void get().reloadIfChanged(path);
        }
        get().setStatus(message, "error");
        return { ok: false, outcome: "failed", submittedContent, message };
      }
    });
  },

  recreateMissingTab: (path) => get().saveTab(path, true),

  saveTab: (path: string, recreateMissing = false) => {
    if (get().tabs.find((tab) => tab.path === path)?.recovery) {
      const message = "Use Save As to write this recovered draft to a new file.";
      get().setStatus(message, "info");
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message });
    }
    const enqueuedState = get();
    const enqueuedTab = enqueuedState.tabs.find((tab) => tab.path === path);
    if (!enqueuedTab || enqueuedTab.kind !== "file" || enqueuedTab.binary || enqueuedTab.tooLarge) {
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message: "File cannot be saved" });
    }
    const workspaceInstanceId = enqueuedState.workspaceInstanceId;
    const tabInstanceId = enqueuedTab.instanceId;
    if (hasActiveFileMutation(workspaceInstanceId, path)) {
      const message = "Wait for the file rename or delete to finish before saving.";
      get().setStatus(message, "error");
      return Promise.resolve<TabSaveResult>({
        ok: false,
        outcome: "unavailable",
        message,
      });
    }

    return enqueueTabSave(workspaceInstanceId, path, async () => {
      let tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
      if (!tab) {
        return { ok: false, outcome: "superseded", message: "Save target was replaced" };
      }
      if (tab.kind !== "file" || tab.binary || tab.tooLarge) {
        return { ok: false, outcome: "unavailable", message: "File cannot be saved" };
      }
      if (recreateMissing ? !tab.missingOnDisk || !tab.staleOnDisk : tab.staleOnDisk) {
        const message = tab.missingOnDisk
          ? "The file was removed. Choose Recreate file to restore this editor version without replacing an existing file."
          : "The disk version changed. Compare, reload or overwrite the observed version before saving.";
        get().setStatus(message, "error");
        return { ok: false, outcome: "unavailable", message };
      }
      const editorSettings = get().settings?.editor;
      const ending = editorSettings?.formatOnSave ? lineEnding(tab.content) : null;
      if (!tab.staleOnDisk && editorSettings?.formatOnSave && ending !== "Mixed EOL" && ending !== "CR") {
        const beforeFormat = tab;
        const eol = (ending ?? lineEnding(tab.savedContent)) === "CRLF" ? "CRLF" : "LF";
        let formatted: string | undefined;
        try {
          formatted = await formatEditorForSave(workspaceInstanceId, tabInstanceId, tab.content, tab.language, editorSettings.tabSize, eol);
        } catch (error) {
          const message = `Could not format ${path}: ${errMessage(error)}`;
          if (getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) get().setStatus(message, "error");
          return { ok: false, outcome: "failed", message };
        }
        tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
        if (!isTextTab(tab) || tab.revision !== beforeFormat.revision || tab.sourceVersion !== beforeFormat.sourceVersion || tab.staleOnDisk ||
          (formatted !== undefined && tab.content !== beforeFormat.content)) {
          return { ok: false, outcome: "superseded", message: "Save target changed during formatting" };
        }
        if (formatted !== undefined && formatted !== tab.content) {
          get().updateContent(path, formatted);
          tab = { ...tab, content: formatted };
        }
      }
      if (!recreateMissing && tab.content === tab.savedContent) {
        return { ok: true, outcome: "unchanged", submittedContent: tab.savedContent };
      }

      const submittedContent = tab.content;
      const submittedRevision = tab.revision;
      const saveRequestToken = nextSaveRequestToken();
      set((st) => {
        if (st.workspaceInstanceId !== workspaceInstanceId) return {};
        return {
          tabs: st.tabs.map((t) =>
            t.path === path && t.instanceId === tabInstanceId ? { ...t, saveRequestToken } : t,
          ),
        };
      });
      try {
        // Round-trip the file's detected encoding so saving a UTF-16/Latin-1 file
        // doesn't silently rewrite it as UTF-8 (empty = UTF-8 for new files).
        const res = await Workspace.WriteFile(path, submittedContent, recreateMissing ? "" : submittedRevision, tab.encoding ?? "");
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message: "Save target was replaced" };
        }
        let applied = false;
        let newerEditsRemain = false;
        set((st) => {
          if (st.workspaceInstanceId !== workspaceInstanceId) return {};
          return {
            tabs: st.tabs.map((t) =>
              t.path === path &&
              t.instanceId === tabInstanceId &&
              t.revision === submittedRevision &&
              t.saveRequestToken === saveRequestToken
                ? (() => {
                    applied = true;
                    newerEditsRemain = t.content !== submittedContent;
                    return {
                      ...t,
                      savedContent: submittedContent,
                      revision: res.revision,
                      staleOnDisk: false,
                      staleRevision: undefined,
                      missingOnDisk: false,
                    };
                  })()
                : t,
            ),
          };
        });
        if (!applied) {
          const message = `${tab.name} was saved, but the editor changed before the result was applied.`;
          if (getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) get().setStatus(message, "error");
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        const warning = res.warning;
        const label = newerEditsRemain ? `Saved ${tab.name}; newer edits remain unsaved` : `Saved ${tab.name}`;
        get().setStatus(warning ? `${label}. ${warning}` : label, warning ? "info" : "success");
        if (recreateMissing) {
          recordFileStateMutation(path);
          void get().loadChildren(dirOf(path));
        }
        void get().loadGitStatus();
        return { ok: true, outcome: "saved", submittedContent, warning };
      } catch (e) {
        const msg = errMessage(e);
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message: msg };
        }
        if (msg.toLowerCase().includes(STALE_MARKER)) {
          void get().reloadIfChanged(path);
          get().setStatus(`${tab.name} changed on disk — save refused. Choose how to resolve the conflict.`, "error");
        } else {
          get().setStatus(msg, "error");
        }
        return { ok: false, outcome: "failed", submittedContent, message: msg };
      }
    });
  },

  overwriteStaleTab: (path: string) => {
    if (get().tabs.find((tab) => tab.path === path)?.recovery) {
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message: "This recovered draft requires Save As." });
    }
    const enqueuedState = get();
    const enqueuedTab = enqueuedState.tabs.find((tab) => tab.path === path);
    if (
      !enqueuedTab ||
      enqueuedTab.kind !== "file" ||
      enqueuedTab.binary ||
      enqueuedTab.tooLarge ||
      !enqueuedTab.staleOnDisk ||
      !enqueuedTab.staleRevision
    ) {
      const message = "The exact disk revision is unavailable; wait for refresh and retry.";
      get().setStatus(message, "error");
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message });
    }
    const workspaceInstanceId = enqueuedState.workspaceInstanceId;
    const tabInstanceId = enqueuedTab.instanceId;
    if (hasActiveFileMutation(workspaceInstanceId, path)) {
      const message = "Wait for the file rename or delete to finish before resolving the conflict.";
      get().setStatus(message, "error");
      return Promise.resolve<TabSaveResult>({ ok: false, outcome: "unavailable", message });
    }

    return enqueueTabSave(workspaceInstanceId, path, async () => {
      const tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
      if (!tab) {
        return { ok: false, outcome: "superseded", message: "Conflict target was replaced" };
      }
      if (
        tab.kind !== "file" ||
        tab.binary ||
        tab.tooLarge ||
        !tab.staleOnDisk ||
        !tab.staleRevision
      ) {
        return { ok: false, outcome: "unavailable", message: "The conflict is no longer current" };
      }

      const submittedContent = tab.content;
      const expectedDiskRevision = tab.staleRevision;
      const saveRequestToken = nextSaveRequestToken();
      set((state) => {
        if (state.workspaceInstanceId !== workspaceInstanceId) return {};
        return {
          tabs: state.tabs.map((candidate) =>
            candidate.path === path && candidate.instanceId === tabInstanceId
              ? { ...candidate, saveRequestToken }
              : candidate,
          ),
        };
      });

      try {
        // This is an explicit overwrite, but it is not unconditional: the
        // backend must still observe the exact external revision shown by the
        // conflict UI. A second external edit makes this call fail stale.
        const result = await Workspace.WriteFile(path, submittedContent, expectedDiskRevision, tab.encoding ?? "");
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message: "Conflict target was replaced" };
        }
        let applied = false;
        let newerEditsRemain = false;
        set((state) => {
          if (state.workspaceInstanceId !== workspaceInstanceId) return {};
          return {
            tabs: state.tabs.map((candidate) => {
              if (
                candidate.path !== path ||
                candidate.instanceId !== tabInstanceId ||
                candidate.staleRevision !== expectedDiskRevision ||
                candidate.saveRequestToken !== saveRequestToken
              ) {
                return candidate;
              }
              applied = true;
              newerEditsRemain = candidate.content !== submittedContent;
              return {
                ...candidate,
                savedContent: submittedContent,
                revision: result.revision,
                staleOnDisk: false,
                staleRevision: undefined,
                missingOnDisk: false,
              };
            }),
          };
        });
        if (!applied) {
          const message = `${tab.name} was overwritten, but a newer conflict state replaced the result.`;
          get().setStatus(message, "error");
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        const warning = result.warning;
        const label = newerEditsRemain
          ? `Overwrote the observed disk version of ${tab.name}; newer editor changes remain unsaved`
          : `Overwrote the observed disk version of ${tab.name}`;
        get().setStatus(warning ? `${label}. ${warning}` : label, warning ? "info" : "success");
        void get().loadGitStatus();
        return { ok: true, outcome: "saved", submittedContent, warning };
      } catch (error) {
        const message = errMessage(error);
        if (!getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId)) {
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        if (message.toLowerCase().includes(STALE_MARKER)) {
          void get().reloadIfChanged(path);
          get().setStatus(`${tab.name} changed again; overwrite was refused. Review the newer disk version.`, "error");
        } else {
          get().setStatus(message, "error");
        }
        return { ok: false, outcome: "failed", submittedContent, message };
      }
    });
  },
});
