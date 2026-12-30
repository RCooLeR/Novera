import { afterEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  status: vi.fn(),
  stage: vi.fn(),
  unstage: vi.fn(),
  stageAll: vi.fn(),
  commit: vi.fn(),
  diff: vi.fn(),
}));

vi.mock("../api/services", () => ({
  Workspace: {},
  Settings: {},
  Git: {
    Status: mocks.status,
    Stage: mocks.stage,
    Unstage: mocks.unstage,
    StageAll: mocks.stageAll,
    Commit: mocks.commit,
    Diff: mocks.diff,
  },
  LLM: {},
  Agent: {},
  Db: {},
  Watcher: {},
  Jobs: {},
  Artifacts: {},
  SecretService: {},
  Shell: {},
  STALE_MARKER: "file changed on disk",
  errMessage: (error: unknown) => (error instanceof Error ? error.message : String(error)),
}));

import type { GitStatus } from "../api/services";
import { useStore } from "./store";

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason?: unknown) => void;
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function gitStatus(head: string): GitStatus {
  return {
    available: true,
    branch: "main",
    head,
    aheadBehind: "",
    reviewToken: "",
    staged: [],
    unstaged: [],
    message: "",
  } as GitStatus;
}

function stagedStatus(head: string, path = "notes.txt", reviewed = `${head}:${path}`): GitStatus {
  return {
    ...gitStatus(head),
    reviewToken: reviewed,
    staged: [{ path, oldPath: "", index: "M", worktree: " ", summary: "modified", staged: true }],
  };
}

function installWorkspace(workspaceInstanceId = 501, status = gitStatus("initial")) {
  useStore.setState({
    workspaceInstanceId,
    workspaceTrusted: true,
    workspaceTransitioning: false,
    root: `workspace-${workspaceInstanceId}`,
    wsName: `workspace-${workspaceInstanceId}`,
    isOpen: true,
    gitStatus: status,
    gitBusy: false,
    gitReviewRequired: false,
    tabs: [],
    activePath: null,
    status: null,
  });
}

afterEach(() => {
  useStore.getState().dismissStatus();
  useStore.setState({
    workspaceInstanceId: 0,
    workspaceTrusted: false,
    workspaceTransitioning: false,
    root: "",
    wsName: "",
    isOpen: false,
    gitStatus: null,
    gitBusy: false,
    gitReviewRequired: false,
    tabs: [],
    activePath: null,
    status: null,
  });
  for (const mock of Object.values(mocks)) mock.mockReset();
});

describe("serialized Git operations", () => {
  it("skips automatic refreshes and mutations while a workspace is restricted", async () => {
    installWorkspace();
    useStore.setState({ workspaceTrusted: false });
    await useStore.getState().loadGitStatus();
    await useStore.getState().stageFile("notes.txt");
    expect(mocks.status).not.toHaveBeenCalled();
    expect(mocks.stage).not.toHaveBeenCalled();
    expect(useStore.getState().gitBusy).toBe(false);
  });

  it("passes the reviewed token into Commit and keeps the draft on a same-path index race", async () => {
    const reviewed = stagedStatus("initial", "notes.txt", "reviewed-blob");
    const restaged = stagedStatus("initial", "notes.txt", "different-blob");
    installWorkspace(501, reviewed);
    const state = useStore.getState();
    state.setGitCommitDraft(state.root, "Draft subject");
    mocks.status.mockResolvedValueOnce(reviewed).mockResolvedValueOnce(restaged);
    mocks.commit.mockResolvedValueOnce({ committed: false, message: "The branch or staged content changed. Review Source Control before committing." });

    await expect(state.commit("Draft subject", "")).resolves.toBe(false);

    expect(mocks.commit).toHaveBeenCalledExactlyOnceWith("Draft subject", "", "reviewed-blob");
    expect(useStore.getState().gitStatus?.reviewToken).toBe("different-blob");
    expect(useStore.getState().gitCommitDrafts[state.root]).toBe("Draft subject");
  });

  it("finishes an older status read before dispatching a newer stage and commits the authoritative post-stage refresh", async () => {
    installWorkspace();
    const oldRead = deferred<GitStatus>();
    const stageBridge = deferred<GitStatus>();
    const refreshed = deferred<GitStatus>();
    mocks.status.mockReturnValueOnce(oldRead.promise).mockReturnValueOnce(refreshed.promise);
    mocks.stage.mockReturnValueOnce(stageBridge.promise);

    const loading = useStore.getState().loadGitStatus();
    const staging = useStore.getState().stageFile("notes.txt");

    expect(useStore.getState().gitBusy).toBe(true);
    expect(mocks.stage).not.toHaveBeenCalled();

    oldRead.resolve(gitStatus("old-read"));
    await vi.waitFor(() => expect(mocks.stage).toHaveBeenCalledWith("notes.txt"));

    stageBridge.resolve(gitStatus("stage-return"));
    await vi.waitFor(() => expect(mocks.status).toHaveBeenCalledTimes(2));
    refreshed.resolve(gitStatus("authoritative-after-stage"));
    await Promise.all([loading, staging]);

    expect(useStore.getState().gitStatus?.head).toBe("authoritative-after-stage");
    expect(useStore.getState().gitBusy).toBe(false);
  });

  it("keeps commit and a store-level stage caller in one busy queue without dropping the later mutation", async () => {
    const reviewed = stagedStatus("initial");
    installWorkspace(501, reviewed);
    const commitBridge = deferred<{
      hash: string;
      shortHash: string;
      subject: string;
      message: string;
      status: GitStatus;
      committed: boolean;
      refreshError: string;
    }>();
    const stageBridge = deferred<GitStatus>();
    mocks.commit.mockReturnValueOnce(commitBridge.promise);
    mocks.status.mockResolvedValueOnce(reviewed).mockResolvedValueOnce(gitStatus("after-commit")).mockResolvedValueOnce(gitStatus("after-stage"));
    mocks.stage.mockReturnValueOnce(stageBridge.promise);

    const committing = useStore.getState().commit("subject", "body");
    const staging = useStore.getState().stageFile("later.txt");

    expect(useStore.getState().gitBusy).toBe(true);
    expect(mocks.stage).not.toHaveBeenCalled();

    commitBridge.resolve({
      hash: "abc123",
      shortHash: "abc123",
      subject: "subject",
      message: "",
      status: gitStatus("commit-return"),
      committed: true,
      refreshError: "",
    });
    await vi.waitFor(() => expect(mocks.stage).toHaveBeenCalledWith("later.txt"));
    expect(useStore.getState().gitBusy).toBe(true);

    stageBridge.resolve(gitStatus("stage-return"));
    await expect(committing).resolves.toBe(true);
    await staging;

    expect(mocks.status).toHaveBeenCalledTimes(3);
    expect(useStore.getState().gitStatus?.head).toBe("after-stage");
    expect(useStore.getState().gitBusy).toBe(false);
  });

  it("refreshes the staged list and preserves the draft when reviewed paths changed", async () => {
    installWorkspace(501, stagedStatus("initial"));
    const state = useStore.getState();
    state.setGitCommitDraft(state.root, "Draft subject");
    const current = stagedStatus("initial", "different.txt");
    mocks.status.mockResolvedValueOnce(current);

    await expect(state.commit("Draft subject", "")).resolves.toBe(false);

    expect(mocks.commit).not.toHaveBeenCalled();
    expect(useStore.getState().gitStatus).toBe(current);
    expect(useStore.getState().gitCommitDrafts[state.root]).toBe("Draft subject");
  });

  it("surfaces the backend explanation instead of opening an empty diff", async () => {
    installWorkspace();
    mocks.diff.mockResolvedValueOnce({ message: "File too large to diff." });
    await useStore.getState().openDiff("large.log");
    expect(useStore.getState().status?.message).toBe("File too large to diff.");
    expect(useStore.getState().tabs).toHaveLength(0);
  });

  it("drops an in-flight read and its queued mutation after the workspace identity changes", async () => {
    installWorkspace(601, gitStatus("workspace-a"));
    const oldRead = deferred<GitStatus>();
    mocks.status.mockReturnValueOnce(oldRead.promise);

    const loading = useStore.getState().loadGitStatus();
    const staging = useStore.getState().stageFile("a-only.txt");
    installWorkspace(602, gitStatus("workspace-b"));

    oldRead.resolve(gitStatus("late-workspace-a"));
    await Promise.all([loading, staging]);

    expect(mocks.stage).not.toHaveBeenCalled();
    expect(useStore.getState().gitStatus?.head).toBe("workspace-b");
    expect(useStore.getState().gitBusy).toBe(false);
  });

  it("reconciles status after an ambiguous mutation rejection", async () => {
    installWorkspace();
    mocks.stage.mockRejectedValueOnce(new Error("index is locked"));
    mocks.status.mockResolvedValueOnce(gitStatus("authoritative-after-error"));

    await useStore.getState().stageFile("notes.txt");

    expect(mocks.status).toHaveBeenCalledTimes(1);
    expect(useStore.getState().gitStatus?.head).toBe("authoritative-after-error");
    expect(useStore.getState().status).toEqual({ message: "Stage failed: index is locked", kind: "error" });
    expect(useStore.getState().gitBusy).toBe(false);
  });

  it("uses the mutation-returned snapshot but surfaces an authoritative refresh failure", async () => {
    installWorkspace();
    mocks.unstage.mockResolvedValueOnce(gitStatus("unstage-return"));
    mocks.status.mockRejectedValueOnce(new Error("status unavailable"));

    await useStore.getState().unstageFile("notes.txt");

    expect(useStore.getState().gitStatus?.head).toBe("unstage-return");
    expect(useStore.getState().status).toEqual({
      message: "Git status refresh failed: status unavailable",
      kind: "error",
    });
    expect(useStore.getState().gitBusy).toBe(false);
  });
});

describe("staged review identity", () => {
  it("invalidates displayed staged content on a focus refresh without discarding the commit message", async () => {
    const initial = stagedStatus("initial", "notes.txt", "blob-1");
    const restaged = stagedStatus("initial", "notes.txt", "blob-2");
    installWorkspace(501, initial);
    mocks.status.mockResolvedValue(initial);
    mocks.diff.mockResolvedValue({ oldText: "before", newText: "version 1", binary: false, message: "" });
    await useStore.getState().openDiff("notes.txt", "", true);
    await useStore.getState().openDiff("notes.txt");
    const state = useStore.getState();
    state.setGitCommitDraft(state.root, "Keep my message");
    mocks.status.mockResolvedValue(restaged);
    await state.loadGitStatus();
    expect(useStore.getState().tabs.map((tab) => tab.path)).toEqual(["diff:u:notes.txt"]);
    expect(useStore.getState().gitReviewRequired).toBe(true);
    expect(useStore.getState().gitCommitDrafts[state.root]).toBe("Keep my message");
    await expect(state.commit("Keep my message", "")).resolves.toBe(false);
    expect(mocks.commit).not.toHaveBeenCalled();
    // Repeated identical refreshes cannot silently acknowledge the changed index.
    await state.loadGitStatus();
    expect(useStore.getState().gitReviewRequired).toBe(true);
    state.acknowledgeGitReview(501, initial);
    expect(useStore.getState().gitReviewRequired).toBe(true);
    state.acknowledgeGitReview(999, restaged);
    expect(useStore.getState().gitReviewRequired).toBe(true);
    state.acknowledgeGitReview(501, restaged);
    expect(useStore.getState().gitReviewRequired).toBe(false);
    mocks.commit.mockResolvedValue({ committed: true, hash: "new", status: gitStatus("new") });
    mocks.status.mockResolvedValueOnce(restaged).mockResolvedValueOnce(gitStatus("new"));
    await expect(state.commit("Keep my message", "")).resolves.toBe(true);
    expect(mocks.commit).toHaveBeenCalledWith("Keep my message", "", "blob-2");
  });

  it("keeps matching staged diffs and allows intentional staging without a stale preview", async () => {
    const initial = stagedStatus("initial");
    installWorkspace(501, initial);
    mocks.status.mockResolvedValue(initial);
    mocks.diff.mockResolvedValue({ oldText: "before", newText: "after", binary: false, message: "" });
    await useStore.getState().openDiff("notes.txt", "", true);
    await useStore.getState().loadGitStatus();
    expect(useStore.getState().tabs).toHaveLength(1);
    expect(useStore.getState().gitReviewRequired).toBe(false);
    useStore.setState({ tabs: [], activePath: null });
    const staged = stagedStatus("initial", "next.txt");
    mocks.stage.mockResolvedValue(staged);
    mocks.status.mockResolvedValue(staged);
    await useStore.getState().stageFile("next.txt");
    expect(useStore.getState().gitReviewRequired).toBe(false);
  });

  it("drops a pending staged diff when the same path is restaged while it is read", async () => {
    const initial = stagedStatus("initial", "notes.txt", "blob-1");
    const restaged = stagedStatus("initial", "notes.txt", "blob-2");
    installWorkspace(501, initial);
    const read = deferred<{ oldText: string; newText: string; binary: boolean; message: string }>();
    mocks.status.mockResolvedValueOnce(initial).mockResolvedValueOnce(restaged);
    mocks.diff.mockReturnValueOnce(read.promise);
    const opening = useStore.getState().openDiff("notes.txt", "", true);
    await vi.waitFor(() => expect(mocks.diff).toHaveBeenCalled());
    read.resolve({ oldText: "before", newText: "outdated bytes", binary: false, message: "" });
    await opening;
    expect(useStore.getState().tabs).toHaveLength(0);
    expect(useStore.getState().gitStatus?.reviewToken).toBe("blob-2");
    expect(useStore.getState().gitReviewRequired).toBe(true);
    mocks.status.mockResolvedValue(restaged);
    mocks.diff.mockResolvedValue({ oldText: "before", newText: "current bytes", binary: false, message: "" });
    await useStore.getState().openDiff("notes.txt", "", true);
    expect(useStore.getState().tabs[0].diffNew).toBe("current bytes");
    expect(useStore.getState().gitReviewRequired).toBe(false);
  });

  it.each(["head", "branch"] as const)("invalidates staged review after a %s change even if the token is unchanged", async (field) => {
    const initial = stagedStatus("initial");
    installWorkspace(501, initial);
    mocks.status.mockResolvedValue({ ...initial, [field]: "changed" });
    await useStore.getState().loadGitStatus();
    expect(useStore.getState().gitReviewRequired).toBe(true);
    useStore.getState().acknowledgeGitReview(501, initial);
    expect(useStore.getState().gitReviewRequired).toBe(true);
    await expect(useStore.getState().commit("subject", "")).resolves.toBe(false);
    expect(mocks.commit).not.toHaveBeenCalled();
  });

  it("requires renewed review after a failed refresh recovers", async () => {
    const initial = stagedStatus("initial");
    installWorkspace(501, initial);
    mocks.status.mockRejectedValueOnce(new Error("status failed"));
    await useStore.getState().loadGitStatus();
    mocks.status.mockResolvedValue(initial);
    await useStore.getState().loadGitStatus();
    expect(useStore.getState().gitReviewRequired).toBe(true);
  });
});

it("refuses conflicted Stage and Stage All in renderer store actions", async () => {
  const status = gitStatus("initial");
  status.unstaged = [{ path: "conflict.txt", oldPath: "", index: "U", worktree: "U", summary: "conflicted", staged: false }];
  installWorkspace(501, status);
  await useStore.getState().stageFile("conflict.txt");
  await useStore.getState().stageAll();
  expect(mocks.stage).not.toHaveBeenCalled();
  expect(mocks.stageAll).not.toHaveBeenCalled();
  expect(useStore.getState().status?.message).toContain("Terminal");
});

describe("background Git status refresh", () => {
  it("keeps controls available and cannot clear a queued mutation's busy guard", async () => {
    installWorkspace(901, stagedStatus("reviewed"));
    const read = deferred<GitStatus>();
    const mutation = deferred<GitStatus>();
    mocks.status.mockReturnValueOnce(read.promise).mockResolvedValueOnce(gitStatus("after-stage"));
    mocks.stage.mockReturnValueOnce(mutation.promise);
    const refreshing = useStore.getState().loadGitStatus(true);
    await vi.waitFor(() => expect(mocks.status).toHaveBeenCalledOnce());
    expect(useStore.getState().gitBusy).toBe(false);
    await useStore.getState().loadGitStatus(true);
    expect(mocks.status).toHaveBeenCalledOnce();
    const staging = useStore.getState().stageFile("notes.txt");
    expect(useStore.getState().gitBusy).toBe(true);
    read.resolve(stagedStatus("obsolete-background"));
    await refreshing;
    await vi.waitFor(() => expect(mocks.stage).toHaveBeenCalledWith("notes.txt"));
    expect(useStore.getState().gitBusy).toBe(true);
    expect(useStore.getState().gitStatus?.head).toBe("reviewed");
    mutation.resolve(gitStatus("stage-return"));
    await staging;
    expect(useStore.getState().gitBusy).toBe(false);
    expect(useStore.getState().gitStatus?.head).toBe("after-stage");
  });

  it("rejects late background status from a replaced workspace", async () => {
    installWorkspace(902);
    const read = deferred<GitStatus>();
    mocks.status.mockReturnValueOnce(read.promise);
    const refreshing = useStore.getState().loadGitStatus(true);
    await vi.waitFor(() => expect(mocks.status).toHaveBeenCalledOnce());
    installWorkspace(903, gitStatus("replacement"));
    read.resolve(stagedStatus("late"));
    await refreshing;
    expect(useStore.getState().gitStatus?.head).toBe("replacement");
    expect(useStore.getState().gitBusy).toBe(false);
  });
});
