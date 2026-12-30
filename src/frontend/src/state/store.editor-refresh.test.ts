import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useStore, type Tab } from "./store";

const api = vi.hoisted(() => ({
  read: vi.fn(), readEncoding: vi.fn(), write: vi.fn(), search: vi.fn(), diagnostics: vi.fn(), files: vi.fn(),
}));
vi.mock("../api/services", () => ({
  Workspace: { ReadFile: api.read, ReadFileWithEncoding: api.readEncoding, WriteFile: api.write,
    Search: api.search, Diagnostics: api.diagnostics, ListAllFiles: api.files },
  Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  STALE_MARKER: "file changed on disk", errMessage: (error: unknown) => String(error),
}));
const disk = (content: string, revision = content, encoding = "utf-8") => ({ content, revision, encoding, binary: false, tooLarge: false });
let tabId = 50000;
const tab = (overrides: Partial<Tab> = {}): Tab => ({ instanceId: ++tabId, path: "notes.txt", name: "notes.txt", kind: "file",
  language: "plaintext", content: "original", savedContent: "original", revision: "original", encoding: "utf-8", binary: false, tooLarge: false, ...overrides });
function install(file = tab()) {
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceInstanceId: tabId,
    tabs: [file], activePath: file.path, loadChildren: vi.fn(async () => {}), loadGitStatus: vi.fn(async () => {}),
  }, true);
  return useStore.getState();
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}
beforeEach(() => { vi.resetAllMocks(); });
afterEach(() => {
  useStore.getState().dismissStatus();
  useStore.setState(useStore.getInitialState(), true);
  vi.useRealTimers();
});

it("backs off continuous watcher changes and eventually displays completed revisioned reads", async () => {
  vi.useFakeTimers();
  const state = install();
  const reads = Array.from({ length: 4 }, () => deferred<ReturnType<typeof disk>>());
  for (const read of reads) api.read.mockReturnValueOnce(read.promise);
  const observed = [state.reloadIfChanged("notes.txt")];
  await vi.advanceTimersByTimeAsync(0);
  observed.push(state.reloadIfChanged("notes.txt"));
  reads[0].resolve(disk("first"));
  await vi.advanceTimersByTimeAsync(249);
  expect(api.read).toHaveBeenCalledTimes(1);
  expect(useStore.getState().tabs[0].content).toBe("original");
  await vi.advanceTimersByTimeAsync(1);
  expect(api.read).toHaveBeenCalledTimes(2);
  observed.push(state.reloadIfChanged("notes.txt"));
  reads[1].resolve(disk("second"));
  await vi.advanceTimersByTimeAsync(500);
  expect(api.read).toHaveBeenCalledTimes(3);
  observed.push(state.reloadIfChanged("notes.txt"));
  reads[2].resolve(disk("third"));
  await vi.advanceTimersByTimeAsync(0);
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "third", revision: "third" });
  expect(useStore.getState().status?.message).toContain("keeps changing");
  await vi.advanceTimersByTimeAsync(999);
  expect(api.read).toHaveBeenCalledTimes(3);
  await vi.advanceTimersByTimeAsync(1);
  reads[3].resolve(disk("fourth"));
  await Promise.all(observed);
  expect(api.read).toHaveBeenCalledTimes(4);
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "fourth", revision: "fourth" });
});

it("does not starve pending Search, Problems or Go to File when only content changes", async () => {
  const state = install();
  const search = deferred<{ matches: never[]; fileCount: number; truncated: boolean }>();
  const problems = deferred<{ items: never[]; fileCount: number; truncated: boolean }>();
  const files = deferred<string[]>();
  api.search.mockReturnValue(search.promise);
  api.diagnostics.mockReturnValue(problems.promise);
  api.files.mockReturnValue(files.promise);
  api.read.mockResolvedValue(disk("new"));
  const scans = [state.runSearch("needle"), state.runDiagnostics(), state.loadAllFiles()];
  await state.reloadIfChanged("notes.txt");
  search.resolve({ matches: [], fileCount: 1, truncated: false });
  problems.resolve({ items: [], fileCount: 1, truncated: false });
  files.resolve(["notes.txt"]);
  await Promise.all(scans);
  expect(useStore.getState()).toMatchObject({ searchResults: { fileCount: 1 }, searchStale: false, searchContentStale: true,
    diagnostics: { fileCount: 1 }, diagnosticsError: null, allFiles: ["notes.txt"], allFilesError: null });
});

it("keeps an externally deleted clean file unsaved until explicitly recreated with a create-only write", async () => {
  const state = install();
  api.read.mockRejectedValue(new Error("file missing"));
  await state.reloadIfChanged("notes.txt", true);
  expect(useStore.getState().tabs[0]).toMatchObject({ missingOnDisk: true, staleOnDisk: true, content: "original" });
  state.requestCloseTab("notes.txt");
  expect(useStore.getState().pendingTabClose).toBe("notes.txt");
  await expect(state.saveTab("notes.txt")).resolves.toMatchObject({ ok: false, outcome: "unavailable" });
  expect(api.write).not.toHaveBeenCalled();
  api.write.mockResolvedValue({ revision: "recreated" });
  await expect(state.recreateMissingTab("notes.txt")).resolves.toMatchObject({ ok: true, outcome: "saved" });
  expect(api.write).toHaveBeenCalledExactlyOnceWith("notes.txt", "original", "", "utf-8");
  expect(useStore.getState().tabs[0]).toMatchObject({ revision: "recreated", missingOnDisk: false, staleOnDisk: false });
});

it("never uses Recreate to replace a new file that appeared at the missing path", async () => {
  const state = install(tab({ missingOnDisk: true, staleOnDisk: true }));
  api.write.mockRejectedValue(new Error("file changed on disk"));
  api.read.mockResolvedValue(disk("replacement"));
  await expect(state.recreateMissingTab("notes.txt")).resolves.toMatchObject({ ok: false, outcome: "failed" });
  await vi.waitFor(() => expect(useStore.getState().tabs[0].staleRevision).toBe("replacement"));
  expect(api.write).toHaveBeenCalledExactlyOnceWith("notes.txt", "original", "", "utf-8");
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "original", savedContent: "original", missingOnDisk: false, staleOnDisk: true });
});

it("preserves the selected source encoding through watcher refresh, disk compare and explicit reload", async () => {
  const state = install(tab({ encoding: "windows-1251" }));
  api.readEncoding.mockResolvedValue(disk("decoded refresh", "disk-2", "windows-1251"));
  await state.reloadIfChanged("notes.txt");
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "decoded refresh", encoding: "windows-1251" });
  state.updateContent("notes.txt", "draft");
  await state.openDiskDiff("notes.txt");
  expect(useStore.getState().tabs.find((item) => item.kind === "diff")?.diffOld).toBe("decoded refresh");
  api.readEncoding.mockResolvedValue(disk("decoded reload", "disk-3", "windows-1251"));
  await state.reloadTab("notes.txt");
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "decoded reload", encoding: "windows-1251" });
  expect(api.readEncoding).toHaveBeenCalledTimes(3);
  expect(api.readEncoding).toHaveBeenCalledWith("notes.txt", "windows-1251");
  expect(api.read).not.toHaveBeenCalled();
});

it("falls back to normal detection if the chosen source decoding is refused", async () => {
  const state = install(tab({ encoding: "shift-jis" }));
  api.readEncoding.mockRejectedValue(new Error("file no longer supports the chosen encoding"));
  api.read.mockResolvedValue(disk("new utf8"));
  await state.reloadTab("notes.txt");
  expect(useStore.getState().tabs[0]).toMatchObject({ content: "new utf8", encoding: "utf-8" });
});

it("keeps an explicit CSV viewer choice through small-file refreshes", async () => {
  const file = tab({ kind: "table", path: "data.csv", name: "data.csv", rel: "data.csv", revision: "", content: "", savedContent: "" });
  const state = install(file);
  state.openTableInViewer("data.csv");
  await state.reloadIfChanged("data.csv");
  expect(useStore.getState().tabs[0]).toMatchObject({ kind: "file", tooLarge: true, forceLargeFileViewer: true, sourceVersion: 1 });
  expect(api.read).not.toHaveBeenCalled();
  api.read.mockResolvedValue(disk("a,b"));
  await state.reloadTab("data.csv");
  expect(useStore.getState().tabs[0]).toMatchObject({ tooLarge: true, forceLargeFileViewer: true });
});

it("keeps the committed revision and reports a backup-cleanup warning as a successful save", async () => {
  const state = install(tab({ content: "edited" }));
  api.write.mockResolvedValue({ revision: "saved", warning: "The file was saved; a backup could not be cleaned up." });
  await expect(state.saveTab("notes.txt")).resolves.toMatchObject({ ok: true, outcome: "saved" });
  expect(useStore.getState().tabs[0]).toMatchObject({ revision: "saved", savedContent: "edited" });
  expect(useStore.getState().status?.message).toContain("backup could not be cleaned up");
});

it("retains successful-write warnings in the final Save All summary", async () => {
  const state = install(tab({ content: "edited" }));
  api.write.mockResolvedValue({ revision: "saved", warning: "A backup could not be cleaned up." });
  await expect(state.saveAll()).resolves.toBe(true);
  expect(useStore.getState().tabs[0]).toMatchObject({ revision: "saved", savedContent: "edited" });
  expect(useStore.getState().status?.message).toContain("A backup could not be cleaned up.");
});
