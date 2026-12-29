import type { StateCreator } from "zustand";
import { Git, errMessage, type GitStatus } from "../../api/services";
import { languageForPath } from "../../lib/workspace/lang";
import { LatestRequest } from "../../lib/async/latestRequest";
import {
  nextTabInstanceId,
  workspaceFileStateGeneration,
  pathChangedSince,
  latestGitOperationAttempt,
  claimGitOperation,
  enqueueGitOperation,
  mutateAndRefreshGit,
} from "../operations";
import type { Tab, State } from "../storeTypes";
import {
  baseName,
  isCurrentGitWorkspace,
  canReportWorkspaceDiagnostic,
  unavailableGitStatus,
  gitMutationError,
} from "../reconcile";

export interface GitSlice {
  // git
  gitStatus: GitStatus | null;
  gitBusy: boolean;
  gitCommitDrafts: Record<string, string>;
  setGitCommitDraft: (workspaceRoot: string, message: string) => void;
  // actions — git
  loadGitStatus: () => Promise<void>;
  stageFile: (rel: string) => Promise<void>;
  unstageFile: (rel: string) => Promise<void>;
  stageAll: () => Promise<void>;
  commit: (subject: string, body: string) => Promise<boolean>;
  openDiff: (rel: string, oldRel?: string, staged?: boolean) => Promise<void>;
}

const diffRequests = new LatestRequest();

function removeGitDiffs(state: State, path?: string) {
  const tabs = state.tabs.filter((tab) => tab.kind !== "diff" || !/^diff:[su]:/.test(tab.path) || (path && tab.rel !== path));
  if (tabs.length === state.tabs.length) return {};
  const activePath = tabs.some((tab) => tab.path === state.activePath) ? state.activePath : tabs.at(-1)?.path ?? null;
  return { tabs, activePath };
}

export const createGitSlice: StateCreator<State, [], [], GitSlice> = (set, get) => ({
  gitStatus: null,
  gitBusy: false,
  gitCommitDrafts: {},
  setGitCommitDraft: (workspaceRoot, message) => set((st) => ({ gitCommitDrafts: { ...st.gitCommitDrafts, [workspaceRoot]: message } })),

  loadGitStatus: async () => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) {
      if (!requested.isOpen) set({ gitStatus: null, gitBusy: false });
      return;
    }
    const workspaceInstanceId = requested.workspaceInstanceId;
    const attempt = claimGitOperation();
    set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        try {
          const status = await Git.Status();
          set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitStatus: status } : {}));
        } catch (error) {
          if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
          const message = errMessage(error);
          // Surface the failure in the panel instead of leaving it stuck on
          // "Loading…" forever when the very first status call throws.
          set({ gitStatus: unavailableGitStatus(message) });
        }
      });
    } finally {
      set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  stageFile: async (rel: string) => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const attempt = claimGitOperation();
    set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const outcome = await mutateAndRefreshGit(() => Git.Stage(rel), (status) => status);
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const message = gitMutationError("Stage", outcome);
        set({ gitStatus: outcome.status ?? unavailableGitStatus(message || "Git status is unavailable.") });
        if (outcome.result) {
          diffRequests.invalidate();
          set((st) => removeGitDiffs(st, rel));
        }
        if (message) get().setStatus(message, "error");
      });
    } finally {
      set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  unstageFile: async (rel: string) => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const attempt = claimGitOperation();
    set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const outcome = await mutateAndRefreshGit(() => Git.Unstage(rel), (status) => status);
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const message = gitMutationError("Unstage", outcome);
        set({ gitStatus: outcome.status ?? unavailableGitStatus(message || "Git status is unavailable.") });
        if (outcome.result) {
          diffRequests.invalidate();
          set((st) => removeGitDiffs(st, rel));
        }
        if (message) get().setStatus(message, "error");
      });
    } finally {
      set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  stageAll: async () => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const attempt = claimGitOperation();
    set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const outcome = await mutateAndRefreshGit(() => Git.StageAll(), (status) => status);
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const message = gitMutationError("Stage all", outcome);
        set({ gitStatus: outcome.status ?? unavailableGitStatus(message || "Git status is unavailable.") });
        if (outcome.result) {
          diffRequests.invalidate();
          set((st) => removeGitDiffs(st));
        }
        if (message) get().setStatus(message, "error");
      });
    } finally {
      set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  commit: async (subject: string, body: string) => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) return false;
    if (!requested.gitStatus?.available || !requested.gitStatus.reviewToken) return false;
    const reviewed = requested.gitStatus.reviewToken;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const attempt = claimGitOperation();
    let committed = false;
    set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        let fresh: GitStatus;
        try {
          fresh = await Git.Status();
        } catch (error) {
          if (isCurrentGitWorkspace(get(), workspaceInstanceId)) {
            const message = errMessage(error);
            set({ gitStatus: unavailableGitStatus(message) });
            get().setStatus(`Could not check staged changes: ${message}`, "error");
          }
          return;
        }
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        if (!fresh.available || reviewed !== fresh.reviewToken) {
          set({ gitStatus: fresh });
          diffRequests.invalidate();
          set((st) => removeGitDiffs(st));
          get().setStatus("The branch or staged content changed. Review Source Control before committing.", "error");
          return;
        }
        const outcome = await mutateAndRefreshGit(
          () => Git.Commit(subject, body, reviewed),
          (result) => result.status ?? null,
        );
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        const message = gitMutationError("Commit", outcome);
        set({ gitStatus: outcome.status ?? unavailableGitStatus(message || "Git status is unavailable.") });
        const result = outcome.result;
        committed = !!result && (result.committed || !!result.hash);
        if (committed || (outcome.status && outcome.status.reviewToken !== reviewed)) {
          diffRequests.invalidate();
          set((st) => removeGitDiffs(st));
        }
        if (message) {
          get().setStatus(message, "error");
          return;
        }
        if (!result) return;
        if (committed) {
          const label = result.shortHash ? `Committed ${result.shortHash}` : result.message || "Commit succeeded.";
          get().setStatus(label, "success");
        } else {
          get().setStatus(result.message || "Nothing was committed.", "error");
        }
      });
      return committed;
    } finally {
      set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  openDiff: async (rel: string, oldRel = "", staged = false) => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) return;
    const request = diffRequests.begin();
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    // Key by staged state so the staged and unstaged diffs of one file open as
    // two distinct tabs instead of overwriting each other.
    const key = `diff:${staged ? "s" : "u"}:${rel}`;
    const label = `${baseName(rel)} ${staged ? "(staged)" : "(working tree)"}`;
    try {
      const d = await Git.Diff(rel, oldRel, staged);
      const current = get();
      if (
        !diffRequests.isCurrent(request) || !canReportWorkspaceDiagnostic(current, workspaceInstanceId) ||
        pathChangedSince(fileGeneration, rel) ||
        (!!oldRel && pathChangedSince(fileGeneration, oldRel))
      ) {
        return;
      }
      const existing = get().tabs.find((t) => t.path === key);
      if (d.message) {
        if (existing) get().closeTab(key);
        get().setStatus(d.message, d.binary ? "info" : "error");
        return;
      }
      get().showWorkspace();
      if (existing) {
        set((st) => ({
          tabs: st.tabs.map((t) =>
            t.path === key ? { ...t, name: label, binary: d.binary, diffOld: d.oldText, diffNew: d.newText } : t,
          ),
          activePath: key,
        }));
        return;
      }
      const tab: Tab = {
        instanceId: nextTabInstanceId(),
        path: key,
        name: label,
        kind: "diff",
        language: languageForPath(rel),
        content: "",
        savedContent: "",
        revision: "",
        binary: d.binary,
        tooLarge: false,
        diffOld: d.oldText,
        diffNew: d.newText,
        rel,
      };
      set((st) => ({ tabs: [...st.tabs, tab], activePath: key }));
    } catch (e) {
      if (diffRequests.isCurrent(request) && canReportWorkspaceDiagnostic(get(), workspaceInstanceId) && !pathChangedSince(fileGeneration, rel)) {
        get().setStatus(errMessage(e), "error");
      }
    }
  },
});
