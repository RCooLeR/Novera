import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  rename: vi.fn(),
  remove: vi.fn(),
  prepareDelete: vi.fn(),
  createFile: vi.fn(),
  createDir: vi.fn(),
  listDir: vi.fn(),
  readFile: vi.fn(),
  writeFile: vi.fn(),
  search: vi.fn(),
  diagnostics: vi.fn(),
  listAllFiles: vi.fn(),
  gitStatus: vi.fn(),
  gitDiff: vi.fn(),
  watch: vi.fn(),
}));

vi.mock("../api/services", () => ({
  Workspace: {
    Rename: mocks.rename,
    PrepareDelete: mocks.prepareDelete,
    Delete: mocks.remove,
    CreateFile: mocks.createFile,
    CreateDir: mocks.createDir,
    ListDir: mocks.listDir,
    ReadFile: mocks.readFile,
    WriteFile: mocks.writeFile,
    Search: mocks.search,
    Diagnostics: mocks.diagnostics,
    ListAllFiles: mocks.listAllFiles,
  },
  Settings: {},
  Git: { Status: mocks.gitStatus, Diff: mocks.gitDiff },
  LLM: {},
  Agent: {},
  Db: {},
  Watcher: { Watch: mocks.watch },
  Jobs: {},
  Artifacts: {},
  SecretService: {},
  Shell: {},
  STALE_MARKER: "file changed on disk",
  errMessage: (error: unknown) => (error instanceof Error ? error.message : String(error)),
}));

import type { Entry, GitStatus } from "../api/services";
import { useStore, type Tab } from "./store";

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

let tabId = 1000;

function fileTab(path: string, content = "saved", savedContent = content): Tab {
  return {
    instanceId: ++tabId,
    path,
    name: path.split("/").pop() ?? path,
    kind: "file",
    language: "plaintext",
    content,
    savedContent,
    revision: `rev:${path}`,
    binary: false,
    tooLarge: false,
    encoding: "utf-8",
  };
}

function tableTab(path: string): Tab {
  return {
    instanceId: ++tabId,
    path,
    name: path.split("/").pop() ?? path,
    kind: "table",
    language: "",
    content: "",
    savedContent: "",
    revision: "",
    binary: false,
    tooLarge: false,
    rel: path,
  };
}

function diffTab(path: string, staged: boolean): Tab {
  return {
    instanceId: ++tabId,
    path: `diff:${staged ? "s" : "u"}:${path}`,
    name: `${path.split("/").pop()} ${staged ? "(staged)" : "(working tree)"}`,
    kind: "diff",
    language: "plaintext",
    content: "",
    savedContent: "",
    revision: "",
    binary: false,
    tooLarge: false,
    rel: path,
    diffOld: "before",
    diffNew: "after",
  };
}

function entry(path: string, isDir = false): Entry {
  return {
    path,
    name: path.split("/").pop() ?? path,
    isDir,
    size: 1,
    modTime: 1,
  } as Entry;
}

function gitStatus(paths: string[] = []): GitStatus {
  return {
    available: true,
    branch: "main",
    head: "abc",
    aheadBehind: "",
    reviewToken: "",
    staged: paths.map((path) => ({ path, oldPath: "", index: "M", worktree: " ", summary: "modified", staged: true })),
    unstaged: paths.map((path) => ({ path, oldPath: "", index: " ", worktree: "M", summary: "modified", staged: false })),
    message: "",
  } as GitStatus;
}

function installWorkspace(tabs: Tab[], workspaceInstanceId = 700) {
  useStore.setState({
    workspaceInstanceId,
    workspaceTrusted: true,
    workspaceTransitioning: false,
    root: `root-${workspaceInstanceId}`,
    wsName: `workspace-${workspaceInstanceId}`,
    isOpen: true,
    childrenByPath: { "": [] },
    expanded: { "": true },
    loadingPath: {},
    selectedPath: null,
    tabs,
    activePath: tabs[0]?.path ?? null,
    gitStatus: gitStatus(),
    gitBusy: false,
    fileMenu: null,
    pendingFileOp: null,
    pendingDelete: null,
    searchQuery: "",
    searchResults: null,
    searching: false,
    pendingReveal: null,
    pendingTabClose: null,
    pendingTabCloseAttemptToken: null,
    pendingTabCloseSaving: false,
    toolResult: null,
    toolBusy: false,
    cleanDump: null,
    dataTools: null,
    allFiles: [],
    loadingAllFiles: false,
    allFilesError: null,
    diagnostics: null,
    loadingDiagnostics: false,
    status: null,
  });
}

beforeEach(() => {
  mocks.rename.mockResolvedValue(undefined);
  mocks.remove.mockResolvedValue(undefined);
  mocks.prepareDelete.mockResolvedValue("review");
  mocks.createFile.mockResolvedValue(entry("new.txt"));
  mocks.createDir.mockResolvedValue(entry("new", true));
  mocks.listDir.mockResolvedValue([]);
  mocks.writeFile.mockResolvedValue({ path: "", revision: "saved-revision" });
  mocks.gitStatus.mockResolvedValue(gitStatus());
  mocks.watch.mockResolvedValue(undefined);
});

afterEach(async () => {
  await Promise.resolve();
  useStore.getState().dismissStatus();
  installWorkspace([], 0);
  useStore.setState({ root: "", wsName: "", isOpen: false, expanded: {}, childrenByPath: {}, gitStatus: null });
  for (const mock of Object.values(mocks)) mock.mockReset();
});

describe("watch recovery", () => {
  it("rechecks clean, dirty and table tabs after a partial watch failure", async () => {
    installWorkspace([fileTab("clean.txt"), fileTab("gone/draft.txt", "draft", "original"), tableTab("data.csv")]);
    mocks.watch.mockRejectedValueOnce(new Error("partial failure"));
    mocks.readFile.mockResolvedValueOnce({ revision: "new", content: "updated" }).mockRejectedValueOnce(new Error("missing"));

    expect(await useStore.getState().recoverWatches()).toBe(false);

    expect(useStore.getState().tabs).toMatchObject([
      { content: "updated", savedContent: "updated", revision: "new" },
      { content: "draft", savedContent: "original", staleOnDisk: true },
      { sourceVersion: 1 },
    ]);
    expect(useStore.getState().status?.message).toContain("partial failure");
  });
});

describe("resource-aware explorer rename reconciliation", () => {
  it("keeps a failed rename dialog open for correction and closes it on success", async () => {
    installWorkspace([fileTab("notes.txt")]);
    mocks.rename.mockRejectedValueOnce(new Error("destination already exists")).mockResolvedValueOnce(undefined);
    const state = useStore.getState();
    state.startRename("notes.txt", "notes.txt");

    await state.submitFileOp("existing.txt");
    expect(useStore.getState()).toMatchObject({
      pendingFileOp: { type: "rename", targetRel: "notes.txt" },
      submittingFileOp: null,
      fileOpError: { message: "destination already exists" },
    });

    await state.submitFileOp("available.txt");
    expect(useStore.getState()).toMatchObject({ pendingFileOp: null, submittingFileOp: null, fileOpError: null });
  });

  it("preserves a leading space and refuses an ambiguous trailing space", async () => {
    installWorkspace([]);
    useStore.getState().startRename("notes.txt", "notes.txt");
    await useStore.getState().submitFileOp("renamed.txt ");
    expect(mocks.rename).not.toHaveBeenCalled();
    expect(useStore.getState().status?.message).toContain("space or dot");
    useStore.getState().startRename("notes.txt", "notes.txt");
    await useStore.getState().submitFileOp(" notes.txt");
    expect(mocks.rename).toHaveBeenCalledWith("notes.txt", " notes.txt");
  });

  it("renames a dirty file and both diff identities without losing content, then watches the new path", async () => {
    const dirty = fileTab("src/old.txt", "unsaved edit", "saved base");
    const unstaged = diffTab("src/old.txt", false);
    const staged = diffTab("src/old.txt", true);
    installWorkspace([dirty, unstaged, staged]);
    const statusRefresh = deferred<GitStatus>();
    mocks.gitStatus.mockReset();
    mocks.gitStatus.mockReturnValue(statusRefresh.promise);
    mocks.listDir.mockResolvedValue([entry("src/new.md")]);
    useStore.setState({
      childrenByPath: { "": [entry("src", true)], src: [entry("src/old.txt")] },
      expanded: { "": true, src: true },
      selectedPath: "src/old.txt",
      activePath: staged.path,
      pendingTabClose: "src/old.txt",
      pendingTabCloseAttemptToken: 91,
      pendingReveal: { path: "src/old.txt", line: 4, column: 2 },
      searchResults: {
        matches: [{ path: "src/old.txt", line: 4, column: 2, text: "hit" }],
        fileCount: 1,
        truncated: false,
      },
      diagnostics: {
        items: [{ path: "src/old.txt", line: 4, column: 2, severity: "warning", kind: "TODO", message: "todo" }],
        fileCount: 1,
        truncated: false,
      },
      allFiles: ["src/old.txt"],
      gitStatus: gitStatus(["src/old.txt"]),
      cleanDump: { rel: "src/old.txt" },
      dataTools: { rel: "src/old.txt" },
      toolResult: { kind: "sql", title: "preview", rel: "src/old.txt", table: "t", out: "src/old.sql", sql: "SQL" },
      pendingFileOp: { type: "rename", targetRel: "src/old.txt", initial: "old.txt", title: "Rename" },
    });

    await useStore.getState().submitFileOp("new.md");

    expect(mocks.rename).toHaveBeenCalledWith("src/old.txt", "src/new.md");
    expect(useStore.getState().tabs).toEqual([
      expect.objectContaining({
        path: "src/new.md",
        name: "new.md",
        language: "markdown",
        content: "unsaved edit",
        savedContent: "saved base",
        revision: "rev:src/old.txt",
      }),
      expect.objectContaining({
        path: "diff:u:src/new.md",
        rel: "src/new.md",
        name: "new.md (working tree)",
        language: "markdown",
      }),
      expect.objectContaining({
        path: "diff:s:src/new.md",
        rel: "src/new.md",
        name: "new.md (staged)",
        language: "markdown",
      }),
    ]);
    expect(useStore.getState()).toMatchObject({
      activePath: "diff:s:src/new.md",
      selectedPath: "src/new.md",
      pendingTabClose: "src/new.md",
      pendingReveal: { path: "src/new.md", line: 4, column: 2 },
      allFiles: ["src/new.md"],
      cleanDump: { rel: "src/new.md" },
      dataTools: { rel: "src/new.md" },
    });
    expect(useStore.getState().searchResults?.matches[0].path).toBe("src/new.md");
    expect(useStore.getState().diagnostics?.items[0].path).toBe("src/new.md");
    expect(useStore.getState().gitStatus?.unstaged[0].path).toBe("src/new.md");
    expect(useStore.getState().toolResult).toMatchObject({ rel: "src/new.md", out: "src/old.sql" });
    await vi.waitFor(() => expect(mocks.watch).toHaveBeenLastCalledWith(["src/new.md"]));

    statusRefresh.resolve(gitStatus(["src/new.md"]));
    await vi.waitFor(() => expect(useStore.getState().gitBusy).toBe(false));
  });

  it("remaps an expanded directory, every descendant resource, and loaded tree key in one commit", async () => {
    const first = fileTab("docs/a.txt");
    const second = fileTab("docs/sub/b.txt", "draft", "base");
    const table = tableTab("docs/sub/data.csv");
    const diff = diffTab("docs/sub/b.txt", false);
    installWorkspace([first, second, table, diff]);
    const staleDescendantLoad = deferred<Entry[]>();
    mocks.listDir.mockImplementation((path: string) =>
      path === "docs/sub" ? staleDescendantLoad.promise : Promise.resolve([entry("manual", true)]),
    );
    useStore.setState({
      childrenByPath: {
        "": [entry("docs", true)],
        docs: [entry("docs/a.txt"), entry("docs/sub", true)],
        "docs/sub": [entry("docs/sub/b.txt"), entry("docs/sub/data.csv")],
      },
      expanded: { "": true, docs: true, "docs/sub": true },
      loadingPath: { docs: true, "docs/sub": true },
      selectedPath: "docs/sub",
      activePath: table.path,
      allFiles: ["docs/a.txt", "docs/sub/b.txt", "docs/sub/data.csv", "other.txt"],
      pendingFileOp: { type: "rename", targetRel: "docs", initial: "docs", title: "Rename" },
    });

    const loadingOldDescendant = useStore.getState().loadChildren("docs/sub");
    await vi.waitFor(() => expect(mocks.listDir).toHaveBeenCalledWith("docs/sub"));
    await useStore.getState().submitFileOp("manual");
    staleDescendantLoad.resolve([entry("docs/sub/stale.txt")]);
    await loadingOldDescendant;

    expect(useStore.getState().tabs.map((tab) => tab.path)).toEqual([
      "manual/a.txt",
      "manual/sub/b.txt",
      "manual/sub/data.csv",
      "diff:u:manual/sub/b.txt",
    ]);
    expect(useStore.getState().tabs[1]).toMatchObject({ content: "draft", savedContent: "base" });
    expect(useStore.getState().tabs[2]).toMatchObject({ rel: "manual/sub/data.csv", name: "data.csv" });
    expect(useStore.getState().activePath).toBe("manual/sub/data.csv");
    expect(useStore.getState().selectedPath).toBe("manual/sub");
    expect(Object.keys(useStore.getState().childrenByPath).sort()).toEqual(["", "manual", "manual/sub"]);
    expect(useStore.getState().childrenByPath["manual/sub"].map((item) => item.path)).toEqual([
      "manual/sub/b.txt",
      "manual/sub/data.csv",
    ]);
    expect(useStore.getState().expanded).toMatchObject({ manual: true, "manual/sub": true });
    expect(useStore.getState().loadingPath).toMatchObject({ manual: false, "manual/sub": false });
    expect(useStore.getState().allFiles).toEqual([
      "manual/a.txt",
      "manual/sub/b.txt",
      "manual/sub/data.csv",
      "other.txt",
    ]);
    await vi.waitFor(() =>
      expect(mocks.watch).toHaveBeenLastCalledWith(["manual/a.txt", "manual/sub/b.txt", "manual/sub/data.csv"]),
    );
  });
});

describe("resource-aware explorer delete reconciliation", () => {
  it("cannot confirm while checking an entry or reopen a cancelled review", async () => {
    installWorkspace([]);
    const check = deferred<string>();
    mocks.prepareDelete.mockReturnValueOnce(check.promise);
    const pending = useStore.getState().requestDelete("item", "item", false);
    expect(mocks.prepareDelete).toHaveBeenCalledWith("item", false);
    await useStore.getState().confirmDelete();
    expect(mocks.remove).not.toHaveBeenCalled();
    useStore.getState().cancelDelete();
    check.resolve("old");
    await pending;
    expect(useStore.getState().pendingDelete).toBeNull();
  });

  it("does not use a late identity check in a replacement workspace", async () => {
    installWorkspace([], 100);
    const check = deferred<string>();
    mocks.prepareDelete.mockReturnValueOnce(check.promise);
    const pending = useStore.getState().requestDelete("item", "item", true);
    installWorkspace([], 101);
    await useStore.getState().requestDelete("item", "item", true);
    check.resolve("old");
    await pending;
    expect(useStore.getState().pendingDelete?.review).toBe("review");
    expect(mocks.remove).not.toHaveBeenCalled();
  });

  it("removes directory descendants and synthetic diff/table tabs, then drops deleted watcher paths", async () => {
    const keep = fileTab("keep.txt");
    const deletedFile = fileTab("gone/a.txt");
    const deletedTable = tableTab("gone/data.csv");
    const deletedDiff = diffTab("gone/a.txt", true);
    installWorkspace([keep, deletedFile, deletedTable, deletedDiff]);
    mocks.listDir.mockResolvedValue([entry("keep.txt")]);
    useStore.setState({
      activePath: deletedDiff.path,
      selectedPath: "gone/a.txt",
      childrenByPath: {
        "": [entry("gone", true), entry("keep.txt")],
        gone: [entry("gone/a.txt"), entry("gone/data.csv")],
      },
      expanded: { "": true, gone: true },
      loadingPath: { gone: true },
      allFiles: ["gone/a.txt", "gone/data.csv", "keep.txt"],
      searchResults: {
        matches: [
          { path: "gone/a.txt", line: 1, column: 1, text: "old" },
          { path: "keep.txt", line: 1, column: 1, text: "keep" },
        ],
        fileCount: 2,
        truncated: false,
      },
      diagnostics: {
        items: [
          { path: "gone/a.txt", line: 1, column: 1, severity: "warning", kind: "TODO", message: "old" },
          { path: "keep.txt", line: 1, column: 1, severity: "warning", kind: "TODO", message: "keep" },
        ],
        fileCount: 2,
        truncated: false,
      },
      cleanDump: { rel: "gone/a.txt" },
      dataTools: { rel: "gone/data.csv" },
      toolResult: { kind: "schema", title: "schema", rel: "gone/data.csv", schema: {} as never },
      pendingDelete: { review: "review", rel: "gone", name: "gone", isDir: true },
    });

    await useStore.getState().confirmDelete();

    expect(mocks.remove).toHaveBeenCalledWith("gone", "review");
    expect(useStore.getState().tabs).toEqual([keep]);
    expect(useStore.getState().activePath).toBe("keep.txt");
    expect(useStore.getState().selectedPath).toBe("");
    expect(useStore.getState().childrenByPath).toEqual({ "": [entry("keep.txt")] });
    expect(useStore.getState().expanded).toEqual({ "": true });
    expect(useStore.getState().loadingPath).toEqual({ "": false });
    expect(useStore.getState().allFiles).toEqual(["keep.txt"]);
    expect(useStore.getState().searchResults?.matches.map((match) => match.path)).toEqual(["keep.txt"]);
    expect(useStore.getState().diagnostics?.items.map((item) => item.path)).toEqual(["keep.txt"]);
    expect(useStore.getState()).toMatchObject({ cleanDump: null, dataTools: null, toolResult: null });
    await vi.waitFor(() => expect(mocks.watch).toHaveBeenLastCalledWith(["keep.txt"]));
  });

  it("refuses to delete a directory containing an already-dirty editor", async () => {
    const dirty = fileTab("gone/sub/notes.txt", "unsaved", "saved");
    installWorkspace([dirty]);
    useStore.setState({ pendingDelete: { review: "review", rel: "gone", name: "gone", isDir: true } });

    await useStore.getState().confirmDelete();

    expect(mocks.remove).not.toHaveBeenCalled();
    expect(useStore.getState().tabs).toEqual([dirty]);
    expect(useStore.getState().status).toEqual({
      message: "Save or close affected unsaved editors before deleting this path.",
      kind: "error",
    });
  });

  it("keeps edits typed after confirmation as a recreatable unsaved draft", async () => {
    const original = fileTab("notes.txt", "saved", "saved");
    installWorkspace([original]);
    const deletion = deferred<void>();
    mocks.remove.mockReturnValue(deletion.promise);
    mocks.listDir.mockResolvedValue([]);
    useStore.setState({ pendingDelete: { review: "review", rel: "notes.txt", name: "notes.txt", isDir: false } });

    const deleting = useStore.getState().confirmDelete();
    await vi.waitFor(() => expect(mocks.remove).toHaveBeenCalledWith("notes.txt", "review"));
    useStore.getState().updateContent("notes.txt", "typed during delete");
    deletion.resolve();
    await deleting;

    expect(useStore.getState().tabs).toEqual([
      expect.objectContaining({
        path: "notes.txt",
        content: "typed during delete",
        savedContent: "saved",
        revision: "",
        staleOnDisk: true,
      }),
    ]);
    expect(useStore.getState().status?.message).toContain("kept as unsaved drafts");
    await vi.waitFor(() => expect(mocks.watch).toHaveBeenLastCalledWith(["notes.txt"]));
  });
});

describe("file-operation ordering and generation safety", () => {
  it("waits for an already-started save before dispatching rename", async () => {
    const dirty = fileTab("notes.txt", "draft", "saved");
    installWorkspace([dirty]);
    const write = deferred<{ path: string; revision: string }>();
    mocks.writeFile.mockReturnValue(write.promise);
    mocks.listDir.mockResolvedValue([entry("renamed.txt")]);

    const saving = useStore.getState().saveTab("notes.txt");
    await vi.waitFor(() => expect(mocks.writeFile).toHaveBeenCalled());
    useStore.setState({ pendingFileOp: { type: "rename", targetRel: "notes.txt", initial: "notes.txt", title: "Rename" } });
    const renaming = useStore.getState().submitFileOp("renamed.txt");
    expect(mocks.rename).not.toHaveBeenCalled();

    write.resolve({ path: "notes.txt", revision: "saved-draft" });
    await saving;
    await vi.waitFor(() => expect(mocks.rename).toHaveBeenCalledWith("notes.txt", "renamed.txt"));
    await renaming;

    expect(useStore.getState().tabs[0]).toMatchObject({
      path: "renamed.txt",
      content: "draft",
      savedContent: "draft",
      revision: "saved-draft",
    });
  });

  it("does not let a late rename response mutate a replacement workspace", async () => {
    const oldTab = fileTab("old.txt");
    installWorkspace([oldTab], 801);
    const rename = deferred<void>();
    mocks.rename.mockReturnValue(rename.promise);
    useStore.setState({ pendingFileOp: { type: "rename", targetRel: "old.txt", initial: "old.txt", title: "Rename" } });

    const renaming = useStore.getState().submitFileOp("new.txt");
    await vi.waitFor(() => expect(mocks.rename).toHaveBeenCalledWith("old.txt", "new.txt"));
    const newTab = fileTab("workspace-b.txt", "B", "B");
    installWorkspace([newTab], 802);
    rename.resolve();
    await renaming;

    expect(useStore.getState()).toMatchObject({ workspaceInstanceId: 802, root: "root-802", activePath: "workspace-b.txt" });
    expect(useStore.getState().tabs).toEqual([newTab]);
    expect(mocks.watch).not.toHaveBeenCalledWith(["new.txt"]);
  });

  it("does not let a late directory-delete response close tabs in a replacement workspace", async () => {
    installWorkspace([fileTab("old/a.txt")], 811);
    const deletion = deferred<void>();
    mocks.remove.mockReturnValue(deletion.promise);
    useStore.setState({ pendingDelete: { review: "review", rel: "old", name: "old", isDir: true } });

    const deleting = useStore.getState().confirmDelete();
    await vi.waitFor(() => expect(mocks.remove).toHaveBeenCalledWith("old", "review"));
    const newTab = fileTab("workspace-b.txt", "B", "B");
    installWorkspace([newTab], 812);
    deletion.resolve();
    await deleting;

    expect(useStore.getState()).toMatchObject({ workspaceInstanceId: 812, root: "root-812", activePath: "workspace-b.txt" });
    expect(useStore.getState().tabs).toEqual([newTab]);
    expect(mocks.watch).not.toHaveBeenCalledWith([]);
  });

  it("reconciles a rename whose bridge rejected after the filesystem commit", async () => {
    const original = fileTab("old.txt", "draft", "base");
    installWorkspace([original]);
    mocks.rename.mockRejectedValue(new Error("bridge response lost"));
    mocks.listDir.mockResolvedValue([entry("new.txt")]);
    useStore.setState({
      childrenByPath: { "": [entry("old.txt")] },
      pendingFileOp: { type: "rename", targetRel: "old.txt", initial: "old.txt", title: "Rename" },
    });

    await useStore.getState().submitFileOp("new.txt");

    expect(useStore.getState().tabs[0]).toMatchObject({ path: "new.txt", content: "draft", savedContent: "base" });
    expect(useStore.getState().status?.message).toContain("Rename completed, but confirmation failed");
    await vi.waitFor(() => expect(mocks.watch).toHaveBeenLastCalledWith(["new.txt"]));
  });

  it("does not let a pre-rename search response restore an obsolete path", async () => {
    const original = fileTab("old.txt");
    installWorkspace([original]);
    const search = deferred<{ matches: { path: string; line: number; column: number; text: string }[]; fileCount: number; truncated: boolean }>();
    mocks.search.mockReturnValue(search.promise);
    mocks.listDir.mockResolvedValue([entry("new.txt")]);
    useStore.setState({
      searchResults: {
        matches: [{ path: "old.txt", line: 1, column: 1, text: "existing" }],
        fileCount: 1,
        truncated: false,
      },
    });

    const searching = useStore.getState().runSearch("needle");
    useStore.setState({ pendingFileOp: { type: "rename", targetRel: "old.txt", initial: "old.txt", title: "Rename" } });
    await useStore.getState().submitFileOp("new.txt");
    search.resolve({
      matches: [{ path: "old.txt", line: 2, column: 1, text: "late" }],
      fileCount: 1,
      truncated: false,
    });
    await searching;

    expect(useStore.getState().searchResults?.matches).toEqual([
      expect.objectContaining({ path: "new.txt", text: "existing" }),
    ]);
    expect(useStore.getState().searching).toBe(false);
  });

  it("keeps only the newest workspace search across an A to B to A query cycle", async () => {
    installWorkspace([fileTab("notes.txt")]);
    type Result = {
      matches: { path: string; line: number; column: number; text: string }[];
      fileCount: number;
      truncated: boolean;
    };
    const firstA = deferred<Result>();
    const middleB = deferred<Result>();
    const secondA = deferred<Result>();
    mocks.search
      .mockReturnValueOnce(firstA.promise)
      .mockReturnValueOnce(middleB.promise)
      .mockReturnValueOnce(secondA.promise);

    const firstPending = useStore.getState().runSearch("alpha");
    useStore.getState().setSearchQuery("beta");
    const middlePending = useStore.getState().runSearch("beta");
    useStore.getState().setSearchQuery("alpha");
    const latestPending = useStore.getState().runSearch("alpha");

    secondA.resolve({
      matches: [{ path: "notes.txt", line: 3, column: 1, text: "latest alpha" }],
      fileCount: 1,
      truncated: false,
    });
    await latestPending;
    firstA.resolve({
      matches: [{ path: "notes.txt", line: 1, column: 1, text: "stale alpha" }],
      fileCount: 1,
      truncated: false,
    });
    middleB.resolve({
      matches: [{ path: "notes.txt", line: 2, column: 1, text: "stale beta" }],
      fileCount: 1,
      truncated: false,
    });
    await Promise.all([firstPending, middlePending]);

    expect(useStore.getState().searchResults?.matches).toEqual([
      expect.objectContaining({ line: 3, text: "latest alpha" }),
    ]);
    expect(useStore.getState().searching).toBe(false);
  });

  it("stops active scans and ignores late completions without clearing the query", async () => {
    installWorkspace([fileTab("notes.txt")]);
    const state = useStore.getState();
    const calls = [mocks.search, mocks.diagnostics, mocks.listAllFiles].map((mock) => {
      const pending = deferred<unknown>();
      const cancel = vi.fn();
      mock.mockReturnValueOnce(Object.assign(pending.promise, { cancel }));
      return { pending, cancel };
    });
    const requests = [state.runSearch("needle"), state.runDiagnostics()];
    state.openPalette("files");
    state.cancelSearch();
    state.cancelDiagnostics();
    state.closePalette();
    for (const { pending, cancel } of calls) {
      expect(cancel).toHaveBeenCalledOnce();
      pending.reject(new Error("late cancellation"));
    }
    await Promise.all(requests);
    expect(useStore.getState()).toMatchObject({
      searching: false, searchQuery: "needle", searchError: null, searchResults: null,
      loadingDiagnostics: false, diagnosticsError: "Scan stopped.", diagnostics: null,
      paletteOpen: false, loadingAllFiles: false, allFilesError: null,
    });
  });

  it("reruns a query in match-case mode and exposes a failure with no actionable results", async () => {
    installWorkspace([fileTab("notes.txt")]);
    mocks.search.mockResolvedValueOnce({
      matches: [{ path: "notes.txt", line: 1, column: 1, text: "needle" }], fileCount: 1, truncated: false,
    }).mockRejectedValueOnce(new Error("search unavailable"));

    const state = useStore.getState();
    await state.runSearch("Needle");
    state.toggleSearchCase();
    await vi.waitFor(() => expect(useStore.getState().searching).toBe(false));

    expect(mocks.search.mock.calls).toEqual([["Needle", false], ["Needle", true]]);
    expect(useStore.getState()).toMatchObject({ searchResults: null, searchError: "search unavailable" });
    useStore.setState({ searchCaseSensitive: false });
  });

  it("replaces only the selected delimited table with a large-file viewer", async () => {
    installWorkspace([]);
    await useStore.getState().openFile("data/items.csv", "items.csv");
    await useStore.getState().openFile("book.xlsx", "book.xlsx");
    useStore.getState().openTableInViewer("data/items.csv");
    useStore.getState().openTableInViewer("book.xlsx");
    expect(useStore.getState().tabs.map((tab) => tab.kind)).toEqual(["table", "table"]);
    useStore.getState().setActive("data/items.csv");
    useStore.getState().openTableInViewer("data/items.csv");
    expect(useStore.getState().tabs[0]).toMatchObject({ path: "data/items.csv", kind: "file", tooLarge: true });
    expect(mocks.readFile).not.toHaveBeenCalled();
  });

  it("watches a newly opened table and refreshes its view without clearing completed scans", async () => {
    installWorkspace([]);
    await useStore.getState().openFile("data/items.csv", "items.csv");
    useStore.setState({
      allFiles: ["data/items.csv"],
      searchResults: {
        matches: [{ path: "data/items.csv", line: 2, column: 1, text: "old" }],
        fileCount: 1,
        truncated: false,
      },
      diagnostics: {
        items: [{ path: "data/items.csv", line: 2, column: 1, severity: "warning", kind: "TODO", message: "old" }],
        fileCount: 1,
        truncated: false,
      },
    });

    await vi.waitFor(() => expect(mocks.watch).toHaveBeenLastCalledWith(["data/items.csv"]));
    await useStore.getState().reloadIfChanged("data/items.csv");

    expect(useStore.getState().tabs[0].sourceVersion).toBe(1);
    expect(useStore.getState()).toMatchObject({ allFiles: ["data/items.csv"], searchResults: { fileCount: 1 }, diagnostics: { fileCount: 1 } });
    expect(mocks.readFile).not.toHaveBeenCalled();
  });

  it("coalesces repeated watcher events and ignores a partial read that finishes after a newer event", async () => {
    const tab = fileTab("notes.txt", "original", "original");
    installWorkspace([tab]);
    type File = { content: string; revision: string; binary: boolean; tooLarge: boolean; encoding: string };
    const first = deferred<File>();
    const second = deferred<File>();
    mocks.readFile.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);

    const observing = useStore.getState().reloadIfChanged(tab.path);
    await vi.waitFor(() => expect(mocks.readFile).toHaveBeenCalledTimes(1));
    const events = [useStore.getState().reloadIfChanged(tab.path), useStore.getState().reloadIfChanged(tab.path)];
    expect(mocks.readFile).toHaveBeenCalledTimes(1);
    const flags = { binary: false, tooLarge: false, encoding: "utf-8" };
    first.resolve({ ...flags, content: "partial", revision: "partial" });
    await vi.waitFor(() => expect(mocks.readFile).toHaveBeenCalledTimes(2));
    expect(useStore.getState().tabs[0].content).toBe("original");

    second.resolve({ ...flags, content: "complete", revision: "complete" });
    await Promise.all([observing, ...events]);
    expect(mocks.readFile).toHaveBeenCalledTimes(2);
    expect(useStore.getState().tabs[0]).toMatchObject({ content: "complete", revision: "complete" });
  });

  it("ignores a watcher read that started before the editor's current save", async () => {
    const tab = fileTab("notes.txt", "draft", "original");
    installWorkspace([tab]);
    const read = deferred<{ content: string; revision: string; binary: boolean; tooLarge: boolean; encoding: string }>();
    const write = deferred<{ revision: string }>();
    mocks.readFile.mockReturnValueOnce(read.promise);
    mocks.writeFile.mockReturnValueOnce(write.promise);

    const observing = useStore.getState().reloadIfChanged(tab.path);
    await vi.waitFor(() => expect(mocks.readFile).toHaveBeenCalledOnce());
    const saving = useStore.getState().saveTab(tab.path);
    await vi.waitFor(() => expect(mocks.writeFile).toHaveBeenCalledOnce());
    read.resolve({ content: "older disk read", revision: "older", binary: false, tooLarge: false, encoding: "utf-8" });
    await observing;
    expect(useStore.getState().tabs[0].staleOnDisk).toBeFalsy();

    write.resolve({ revision: "saved-rev" });
    await expect(saving).resolves.toMatchObject({ ok: true });
    expect(useStore.getState().tabs[0]).toMatchObject({ content: "draft", savedContent: "draft", revision: "saved-rev" });
  });
});
