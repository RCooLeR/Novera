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
  gitReviewRequired: boolean;
  acknowledgeGitReview: (workspaceInstanceId: number, snapshot: GitStatus) => void;
  gitCommitDrafts: Record<string, string>;
  setGitCommitDraft: (workspaceRoot: string, message: string) => void;
  // actions — git
  loadGitStatus: (background?: boolean) => Promise<void>;
  stageFile: (rel: string) => Promise<void>;
  unstageFile: (rel: string) => Promise<void>;
  stageAll: () => Promise<void>;
  commit: (subject: string, body: string) => Promise<boolean>;
  openDiff: (rel: string, oldRel?: string, staged?: boolean) => Promise<void>;
}

const diffRequests = new LatestRequest();
const backgroundStatusReads = new Set<number>();

function removeGitDiffs(state: State, path?: string) {
  const tabs = state.tabs.filter((tab) => tab.kind !== "diff" || !/^diff:[su]:/.test(tab.path) || (path && tab.rel !== path));
  if (tabs.length === state.tabs.length) return {};
  const activePath = tabs.some((tab) => tab.path === state.activePath) ? state.activePath : tabs.at(-1)?.path ?? null;
  return { tabs, activePath };
}

const reviewNotice = "The branch or staged content changed. Review the staged changes again before committing.";

function sameGitSnapshot(left: GitStatus | null, right: GitStatus): boolean {
  return !!left && left.available === right.available && left.branch === right.branch &&
    left.head === right.head && left.reviewToken === right.reviewToken;
}

function acceptGitStatus(state: State, status: GitStatus, userMutation = false): Partial<State> {
  if ((state.gitStatus && !sameGitSnapshot(state.gitStatus, status)) || !status.available) {
    diffRequests.invalidate();
    const tabs = state.tabs.filter((tab) => tab.kind !== "diff" || !tab.path.startsWith("diff:s:"));
    return {
      gitStatus: status,
      gitReviewRequired: state.gitReviewRequired || !userMutation || state.tabs.some((tab) => tab.path.startsWith("diff:s:")),
      tabs,
      activePath: tabs.some((tab) => tab.path === state.activePath) ? state.activePath : tabs.at(-1)?.path ?? null,
    };
  }
  return { gitStatus: status };
}

export const createGitSlice: StateCreator<State, [], [], GitSlice> = (set, get) => ({
  gitStatus: null,
  gitBusy: false,
  gitReviewRequired: false,
  acknowledgeGitReview: (workspaceInstanceId, snapshot) => {
    const state = get();
    if (isCurrentGitWorkspace(state, workspaceInstanceId) && !state.gitBusy &&
      state.gitStatus?.available && snapshot.reviewToken && sameGitSnapshot(state.gitStatus, snapshot)) {
      set({ gitReviewRequired: false });
    }
  },
  gitCommitDrafts: {},
  setGitCommitDraft: (workspaceRoot, message) => set((st) => ({ gitCommitDrafts: { ...st.gitCommitDrafts, [workspaceRoot]: message } })),

  loadGitStatus: async (background = false) => {
    const requested = get();
    if (!requested.isOpen || !requested.workspaceTrusted || requested.workspaceTransitioning) {
      if (!requested.isOpen) set({ gitStatus: null, gitBusy: false });
      return;
    }
    const workspaceInstanceId = requested.workspaceInstanceId;
    if (background && (requested.gitBusy || backgroundStatusReads.has(workspaceInstanceId))) return;
    if (background) backgroundStatusReads.add(workspaceInstanceId);
    const attempt = claimGitOperation();
    if (!background) set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) ? { gitBusy: true } : {}));
    try {
      await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        try {
          const status = await Git.Status();
          set((st) => (isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? acceptGitStatus(st, status) : {}));
        } catch (error) {
          if (!isCurrentGitWorkspace(get(), workspaceInstanceId) || attempt !== latestGitOperationAttempt) return;
          const message = errMessage(error);
          // Surface the failure in the panel instead of leaving it stuck on
          // "Loading…" forever when the very first status call throws.
          set((st) => acceptGitStatus(st, unavailableGitStatus(message)));
        }
      });
    } finally {
      if (background) backgroundStatusReads.delete(workspaceInstanceId);
      if (!background) set((st) =>
        isCurrentGitWorkspace(st, workspaceInstanceId) && attempt === latestGitOperationAttempt ? { gitBusy: false } : {},
      );
    }
  },

  stageFile: async (rel: string) => {
    const requested = get();
    if (requested.gitStatus?.unstaged.some((change) => change.path === rel && change.summary === "conflicted")) {
      requested.setStatus("Resolve conflicts and stage the resolved file in Terminal.", "error");
      return;
    }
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
        set((st) => acceptGitStatus(st, outcome.status ?? unavailableGitStatus(message || "Git status is unavailable."), true));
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
        set((st) => acceptGitStatus(st, outcome.status ?? unavailableGitStatus(message || "Git status is unavailable."), true));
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
    if (requested.gitStatus?.unstaged.some((change) => change.summary === "conflicted")) {
      requested.setStatus("Resolve conflicts and stage the resolved files in Terminal before staging all changes.", "error");
      return;
    }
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
        set((st) => acceptGitStatus(st, outcome.status ?? unavailableGitStatus(message || "Git status is unavailable."), true));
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
    if (requested.gitReviewRequired) {
      requested.setStatus(reviewNotice, "error");
      return false;
    }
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
            set((st) => acceptGitStatus(st, unavailableGitStatus(message)));
            get().setStatus(`Could not check staged changes: ${message}`, "error");
          }
          return;
        }
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId)) return;
        if (!sameGitSnapshot(requested.gitStatus, fresh) || get().gitReviewRequired) {
          set((st) => ({ ...acceptGitStatus(st, fresh), gitReviewRequired: true }));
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
        set((st) => acceptGitStatus(st, outcome.status ?? unavailableGitStatus(message || "Git status is unavailable.")));
        const result = outcome.result;
        committed = !!result && (result.committed || !!result.hash);
        if (committed && outcome.status?.available && outcome.status.staged.length === 0) {
          set({ gitReviewRequired: false });
        }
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
      const d = staged ? await enqueueGitOperation(async () => {
        if (!isCurrentGitWorkspace(get(), workspaceInstanceId) || !diffRequests.isCurrent(request)) return null;
        const before = await Git.Status();
        set((st) => isCurrentGitWorkspace(st, workspaceInstanceId) ? acceptGitStatus(st, before) : {});
        if (!sameGitSnapshot(requested.gitStatus, before) || !diffRequests.isCurrent(request)) return null;
        const diff = await Git.Diff(rel, oldRel, true);
        const after = await Git.Status();
        set((st) => isCurrentGitWorkspace(st, workspaceInstanceId) ? acceptGitStatus(st, after) : {});
        return sameGitSnapshot(before, after) ? diff : null;
      }) : await Git.Diff(rel, oldRel, false);
      if (!d) return;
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
          ...(staged ? { gitReviewRequired: false } : {}),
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
      set((st) => ({ tabs: [...st.tabs, tab], activePath: key, ...(staged ? { gitReviewRequired: false } : {}) }));
    } catch (e) {
      if (diffRequests.isCurrent(request) && canReportWorkspaceDiagnostic(get(), workspaceInstanceId) && !pathChangedSince(fileGeneration, rel)) {
        if (staged) set((st) => acceptGitStatus(st, unavailableGitStatus(errMessage(e))));
        get().setStatus(errMessage(e), "error");
      }
    }
  },
});
