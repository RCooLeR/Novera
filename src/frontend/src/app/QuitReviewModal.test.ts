// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Application } from "@wailsio/runtime";
import { useStore, type Tab } from "../state/store";
import { blockNativeClose, confirmSessionClose, sessionWarnings } from "../state/sessionReview";
import CloseTabModal from "../features/editor/CloseTabModal";
import { reviewUnsavedChanges, runMenuAction } from "./menuActions";
import QuitReviewModal from "./QuitReviewModal";

vi.mock("@wailsio/runtime", () => ({ Application: { Quit: vi.fn() } }));
vi.mock("../features/editor", () => ({}));
vi.mock("../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {},
  Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));

function draft(instanceId: number, overrides: Partial<Tab> = {}): Tab {
  return {
    instanceId, path: `folder-${instanceId}/notes.txt`, name: "notes.txt",
    kind: "file", content: "draft", savedContent: "original", revision: "rev",
    binary: false, tooLarge: false, language: "plaintext", ...overrides,
  };
}

let host: HTMLDivElement;
let root: Root;
const button = (text: string) => Array.from(host.querySelectorAll("button")).find((item) => item.textContent === text);

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ isOpen: true, tabs: [draft(1), draft(2)] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

async function openReview() {
  runMenuAction("quit");
  expect(useStore.getState().quitReviewOpen).toBe(true);
  await act(async () => root.render(createElement(QuitReviewModal)));
}

describe("review unsaved work", () => {
  it("allows a pending folder change to be reviewed and quit once", async () => {
    useStore.setState({ tabs: [], workspaceTransitioning: true });
    expect(blockNativeClose(useStore.getState())).toBe(true);
    await openReview();
    expect(host.textContent).toContain("folder change");
    await act(async () => button("Quit anyway")!.click());
    expect(Application.Quit).toHaveBeenCalledOnce();
    expect(blockNativeClose(useStore.getState())).toBe(false);
    expect(blockNativeClose(useStore.getState())).toBe(true);
  });

  it("cancels a quit request without letting a slow save close the window later", async () => {
    let resolve!: () => void;
    const promise = new Promise<void>((done) => { resolve = done; });
    const saveTab = vi.fn(async () => {
      await promise;
      return { ok: true, outcome: "saved", submittedContent: "draft" } as const;
    });
    useStore.setState({ saveTab });
    await openReview();
    await act(async () => button("Save All & Quit")!.click());
    await act(async () => button("Cancel")!.click());
    expect(useStore.getState().quitReviewOpen).toBe(false);
    await act(async () => resolve());
    expect(saveTab).toHaveBeenCalledOnce();
    expect(Application.Quit).not.toHaveBeenCalled();
  });

  it("does not dismiss a cleanup warning after the last write committed", async () => {
    useStore.setState({ tabs: [draft(1)], saveTab: async () => {
      useStore.setState({ tabs: [] });
      return { ok: true, outcome: "saved", submittedContent: "draft", warning: "Backup retained" };
    } });
    await openReview();
    await act(async () => button("Save All & Quit")!.click());
    expect(Application.Quit).not.toHaveBeenCalled();
    expect(useStore.getState().quitReviewOpen).toBe(true);
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("Backup retained");
    await act(async () => button("End session & quit")!.click());
    expect(Application.Quit).toHaveBeenCalledOnce();
  });

  it("reviews edited SQL on switch and all commit drafts only on quit", async () => {
    useStore.setState({ tabs: [], dbGeneratedSql: { db: "SELECT 1" }, dbSql: { db: "SELECT 1" } });
    expect(blockNativeClose(useStore.getState())).toBe(false);
    useStore.getState().setGitCommitDraft("other folder", "subject");
    expect(sessionWarnings(useStore.getState())).toEqual([]);
    expect(blockNativeClose(useStore.getState())).toBe(true);
    useStore.getState().setDbSql("db", "SELECT 2");
    expect(sessionWarnings(useStore.getState()).join(" ")).toContain("SQL");
    await openReview();
    expect(host.textContent).toContain("SQL");
    expect(host.textContent).toContain("Commit message");
    confirmSessionClose(useStore.getState());
    await act(async () => useStore.getState().setDbSql("db", "SELECT 3"));
    expect(blockNativeClose(useStore.getState())).toBe(true);
  });

  it("lists only unsaved paths, opens the selected draft and keeps staged edits out of bulk save", async () => {
    useStore.setState({ tabs: [
      draft(1, { staleOnDisk: true }),
      draft(2, { tooLarge: true, largeFileDirty: true }),
      draft(3, { content: "original" }),
    ] });
    await openReview();
    expect(host.querySelectorAll("li")).toHaveLength(2);
    expect(host.textContent).toContain("Changed on disk");
    expect(host.textContent).toContain("Save a copy");
    expect(button("Save All & Quit")).toBeUndefined();
    await act(async () => host.querySelectorAll<HTMLButtonElement>("li button")[1].click());
    expect(useStore.getState()).toMatchObject({ activePath: "folder-2/notes.txt", quitReviewOpen: false });
    expect(Application.Quit).not.toHaveBeenCalled();
  });

  it("saves each reviewed file and requests a new close only when all are clean", async () => {
    const saveTab = vi.fn(async (path: string) => {
      useStore.getState().updateContent(path, "original");
      return { ok: true, outcome: "saved", submittedContent: "draft" } as const;
    });
    useStore.setState({ saveTab });
    await openReview();
    await act(async () => button("Save All & Quit")!.click());
    expect(saveTab.mock.calls).toEqual([["folder-1/notes.txt"], ["folder-2/notes.txt"]]);
    expect(Application.Quit).toHaveBeenCalledOnce();
    expect(useStore.getState().quitReviewOpen).toBe(false);
  });

  it("stops before saving a replacement tab with the same path", async () => {
    const saveTab = vi.fn(async () => {
      useStore.setState({ tabs: [draft(3, { path: "folder-2/notes.txt" })] });
      return { ok: true, outcome: "saved", submittedContent: "draft" } as const;
    });
    useStore.setState({ saveTab });
    await openReview();
    await act(async () => button("Save All & Quit")!.click());
    expect(saveTab).toHaveBeenCalledOnce();
    expect(Application.Quit).not.toHaveBeenCalled();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("changed");
  });

  it("keeps the review open for an edit that arrives during the final save", async () => {
    useStore.setState({
      tabs: [draft(1)],
      saveTab: async (path) => {
        useStore.getState().updateContent(path, "updated");
        return { ok: true, outcome: "saved", submittedContent: "draft" };
      },
    });
    await openReview();
    await act(async () => button("Save All & Quit")!.click());
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("new changes");
    expect(Application.Quit).not.toHaveBeenCalled();
    await act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
    expect(useStore.getState().quitReviewOpen).toBe(false);
  });

  it("shows the save error in the active close dialog without stacking a second prompt", async () => {
    useStore.setState({ saveTab: async () => ({ ok: false, outcome: "failed", message: "Disk full" }) });
    useStore.getState().requestCloseTab("folder-1/notes.txt");
    await act(async () => root.render(createElement(CloseTabModal)));
    reviewUnsavedChanges();
    expect(useStore.getState().quitReviewOpen).toBe(false);
    await act(async () => button("Save & Close")!.click());
    expect(host.querySelector('[role="alert"]')?.textContent).toBe("Disk full");
    expect(useStore.getState().tabs).toHaveLength(2);
    expect(Application.Quit).not.toHaveBeenCalled();
  });
});

describe("session departure", () => {
  it("reviews drafts and terminal activity even after the last editor is saved", async () => {
    useStore.setState({ tabs: [], chatDraft: "unfinished", terminalSessionId: "shell" });
    await openReview();
    expect(host.textContent).toContain("History and drafts");
    expect(host.textContent).toContain("terminal session");
    expect(blockNativeClose(useStore.getState())).toBe(true);
    await act(async () => button("End session & quit")!.click());
    expect(Application.Quit).toHaveBeenCalledOnce();
    expect(blockNativeClose(useStore.getState())).toBe(false);
    expect(blockNativeClose(useStore.getState())).toBe(true);
  });

  it("keeps a new edit or a new task from inheriting permission to quit", () => {
    useStore.setState({ tabs: [], chatDraft: "first" });
    confirmSessionClose(useStore.getState());
    useStore.setState({ chatDraft: "changed" });
    expect(blockNativeClose(useStore.getState())).toBe(true);
    confirmSessionClose(useStore.getState());
    useStore.setState({ tabs: [draft(4)] });
    expect(blockNativeClose(useStore.getState())).toBe(true);
  });

  it("checks for session work before opening another folder", async () => {
    const open = vi.fn();
    useStore.setState({ tabs: [], chatDraft: "draft", openWorkspace: open });
    await useStore.getState().requestFolderChange("second");
    expect(open).not.toHaveBeenCalled();
    expect(useStore.getState().folderReview?.path).toBe("second");
    expect(useStore.getState().chatDraft).toBe("draft");
  });
});
