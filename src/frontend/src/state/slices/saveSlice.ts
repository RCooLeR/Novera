import type { StateCreator } from "zustand";
import { Workspace, errMessage, STALE_MARKER } from "../../api/services";
import type { TabSaveResult, State } from "../storeTypes";
import { nextSaveRequestToken, hasActiveFileMutation, enqueueTabSave } from "../operations";
import { getSaveTarget } from "../reconcile";

export interface SaveSlice {
  updateContent: (path: string, content: string) => void;
  saveActive: () => Promise<void>;
  saveTab: (path: string) => Promise<TabSaveResult>;
  overwriteStaleTab: (path: string) => Promise<TabSaveResult>;
  convertEncoding: (path: string, encoding: string) => Promise<TabSaveResult>;
}

export const createSaveSlice: StateCreator<State, [], [], SaveSlice> = (set, get) => ({

  updateContent: (path: string, content: string) =>
    set((st) => ({ tabs: st.tabs.map((t) => (t.path === path ? { ...t, content } : t)) })),

  saveActive: async () => {
    const { activePath } = get();
    if (activePath) await get().saveTab(activePath);
  },

  // Rewrite the file in a different on-disk encoding (e.g. UTF-16 -> UTF-8). The
  // text is unchanged; this is an explicit, immediate re-encode of the bytes.
  convertEncoding: (path: string, encoding: string) => {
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
      const tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
      if (!tab) {
        return { ok: false, outcome: "superseded", message: "Save target was replaced" };
      }
      if (tab.kind !== "file" || tab.binary || tab.tooLarge) {
        return { ok: false, outcome: "unavailable", message: "File cannot be saved" };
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
        get().setStatus(
          newerEditsRemain ? `Saved ${tab.name} as ${encoding}; newer edits remain unsaved` : `Saved ${tab.name} as ${encoding}`,
          "success",
        );
        return { ok: true, outcome: "saved", submittedContent };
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

  saveTab: (path: string) => {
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
      const tab = getSaveTarget(get(), workspaceInstanceId, path, tabInstanceId);
      if (!tab) {
        return { ok: false, outcome: "superseded", message: "Save target was replaced" };
      }
      if (tab.kind !== "file" || tab.binary || tab.tooLarge) {
        return { ok: false, outcome: "unavailable", message: "File cannot be saved" };
      }
      if (tab.content === tab.savedContent) {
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
        const res = await Workspace.WriteFile(path, submittedContent, submittedRevision, tab.encoding ?? "");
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
        get().setStatus(newerEditsRemain ? `Saved ${tab.name}; newer edits remain unsaved` : `Saved ${tab.name}`, "success");
        void get().loadGitStatus();
        return { ok: true, outcome: "saved", submittedContent };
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
              };
            }),
          };
        });
        if (!applied) {
          const message = `${tab.name} was overwritten, but a newer conflict state replaced the result.`;
          get().setStatus(message, "error");
          return { ok: false, outcome: "superseded", submittedContent, message };
        }
        get().setStatus(
          newerEditsRemain
            ? `Overwrote the observed disk version of ${tab.name}; newer editor changes remain unsaved`
            : `Overwrote the observed disk version of ${tab.name}`,
          "success",
        );
        void get().loadGitStatus();
        return { ok: true, outcome: "saved", submittedContent };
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
