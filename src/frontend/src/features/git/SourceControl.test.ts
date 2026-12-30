// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import type { GitStatus } from "../../api/services";
import { useStore } from "../../state/store";
import SourceControl from "./SourceControl";

const api = vi.hoisted(() => ({ status: vi.fn(), stage: vi.fn() }));
vi.mock("../../api/services", () => ({
  Workspace: {}, Settings: {}, Git: { Status: api.status, Stage: api.stage }, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {},
  Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {}, errMessage: (error: unknown) => String(error),
}));

it("keeps the commit message and blocks committing changed staged contents until explicitly reviewed", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const status: GitStatus = {
    available: true, branch: "main", head: "head", reviewToken: "new-token", aheadBehind: "", message: "",
    staged: [{ path: "notes.txt", oldPath: "", index: "M", worktree: " ", summary: "modified", staged: true }],
    unstaged: [{ path: "conflict.txt", oldPath: "", index: "U", worktree: "U", summary: "conflicted", staged: false }],
  };
  const commit = vi.fn(async () => false);
  useStore.setState({ ...useStore.getInitialState(), root: "workspace", isOpen: true, workspaceTrusted: true,
    workspaceInstanceId: 1, gitStatus: status, gitReviewRequired: true, gitCommitDrafts: { workspace: "Preserved subject" },
    loadGitStatus: vi.fn(async () => {}), commit,
  }, true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(SourceControl)));
    const message = host.querySelector("textarea")!;
    const commitButton = () => Array.from(host.querySelectorAll("button")).find((button) => button.textContent?.includes("Commit ("))!;
    expect(message.value).toBe("Preserved subject");
    expect(commitButton().disabled).toBe(true);
    expect(host.textContent).toContain("review the current changes");
    expect(host.querySelector<HTMLButtonElement>("[aria-label='Stage all']")!.disabled).toBe(true);
    expect(host.querySelector<HTMLButtonElement>("[title='Resolve conflicts in Terminal before staging']")!.disabled).toBe(true);
    expect(host.textContent).toContain("Resolve conflicts and stage the resolved files in Terminal");
    await act(async () => message.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true })));
    expect(commit).not.toHaveBeenCalled();
    const review = Array.from(host.querySelectorAll("button")).find((button) => button.textContent?.includes("I reviewed"))!;
    await act(async () => review.click());
    expect(useStore.getState().gitReviewRequired).toBe(false);
    expect(message.value).toBe("Preserved subject");
  } finally {
    await act(async () => root.unmount());
    host.remove();
    useStore.setState(useStore.getInitialState(), true);
    vi.unstubAllGlobals();
  }
});

it("keeps path-named buttons focused and clickable during automatic focus refresh", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const status: GitStatus = { available: true, branch: "main", head: "head", reviewToken: "token", aheadBehind: "", message: "",
    staged: [{ path: "docs/staged.txt", oldPath: "", index: "M", worktree: " ", summary: "modified", staged: true }],
    unstaged: [{ path: "src/notes.txt", oldPath: "", index: " ", worktree: "M", summary: "modified", staged: false }] };
  let resolve!: (status: GitStatus) => void;
  api.status.mockReset().mockReturnValueOnce(new Promise<GitStatus>((yes) => { resolve = yes; })).mockResolvedValue(status);
  api.stage.mockReset().mockResolvedValue(status);
  useStore.setState({ ...useStore.getInitialState(), root: "workspace", isOpen: true, workspaceTrusted: true,
    workspaceInstanceId: 908, gitStatus: status }, true);
  const host = document.createElement("div"); document.body.append(host); const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(SourceControl)));
    const stage = host.querySelector<HTMLButtonElement>('[aria-label="Stage src/notes.txt"]')!;
    expect(host.querySelector('[aria-label="Unstage docs/staged.txt"]')).toBeTruthy();
    stage.focus();
    await act(async () => window.dispatchEvent(new Event("focus")));
    expect(stage.disabled).toBe(false);
    expect(document.activeElement).toBe(stage);
    expect(api.status).toHaveBeenCalledOnce();
    await act(async () => stage.click());
    expect(useStore.getState().gitBusy).toBe(true);
    expect(api.stage).not.toHaveBeenCalled();
    await act(async () => { resolve(status); await vi.waitFor(() => expect(api.stage).toHaveBeenCalledWith("src/notes.txt")); });
    expect(api.stage).toHaveBeenCalledOnce();
    expect(useStore.getState().gitBusy).toBe(false);
  } finally {
    await act(async () => root.unmount()); host.remove();
    useStore.setState(useStore.getInitialState(), true); vi.unstubAllGlobals();
  }
});
