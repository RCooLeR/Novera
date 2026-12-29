import { afterEach, beforeEach, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({ begin: vi.fn(), store: vi.fn(), readFile: vi.fn(), writeFile: vi.fn() }));
vi.mock("../api/services", () => ({
  DraftRecovery: { Begin: mocks.begin, Store: mocks.store },
  Workspace: { ReadFile: mocks.readFile, WriteFile: mocks.writeFile, ListDir: vi.fn(async () => []) },
  Settings: {}, Git: {}, Term: {}, LLM: {}, Agent: {}, Db: {}, Watcher: { Watch: vi.fn(async () => {}) },
  Jobs: {}, Artifacts: {}, BigFile: {}, Shell: {}, SecretService: {},
  STALE_MARKER: "file changed on disk",
  errMessage: (error: unknown) => String(error),
}));

import { isUnsavedResourceTab, useStore, type Tab } from "./store";

const draft = { path: "notes.txt", content: "unsaved text", revision: "previous", encoding: "utf-8", detached: false };

function openFolder(tabs: Tab[] = []) {
  useStore.setState({ root: "local-folder", workspaceInstanceId: 101, isOpen: true, tabs });
  useStore.getState().enableDraftRecovery();
}

beforeEach(() => {
  for (const mock of Object.values(mocks)) mock.mockReset();
  mocks.store.mockResolvedValue(true);
  useStore.setState(useStore.getInitialState(), true);
});

afterEach(() => {
  useStore.getState().dismissStatus();
  useStore.setState(useStore.getInitialState(), true);
});

it("keeps the pending snapshot through startup and recovers editable copies without reading or overwriting their source", async () => {
  mocks.begin.mockResolvedValue({ lease: "initial", drafts: [draft] });
  openFolder();
  await vi.waitFor(() => expect(useStore.getState().draftRecoveryPending).toHaveLength(1));
  expect(mocks.store).not.toHaveBeenCalled();

  useStore.getState().restoreDraftRecovery();
  const [recovered] = useStore.getState().tabs;
  expect(recovered).toMatchObject({ content: "unsaved text", recovery: { originalPath: "notes.txt" } });
  expect(isUnsavedResourceTab(recovered)).toBe(true);
  expect(mocks.readFile).not.toHaveBeenCalled();
  await expect(useStore.getState().saveTab(recovered.path)).resolves.toMatchObject({ ok: false });
  expect(mocks.writeFile).not.toHaveBeenCalled();
  await vi.waitFor(() => expect(mocks.store).toHaveBeenCalledWith("initial", 1, [{ ...draft, detached: true }]));

  mocks.writeFile.mockResolvedValue({ revision: "new-file" });
  useStore.getState().requestSaveCopy("as", recovered.path);
  await expect(useStore.getState().saveCopyTo("notes-recovered.txt")).resolves.toBeNull();
  expect(mocks.writeFile).toHaveBeenCalledExactlyOnceWith("notes-recovered.txt", draft.content, "", "utf-8");
  expect(useStore.getState().tabs[0]).toMatchObject({ path: "notes-recovered.txt", revision: "new-file", savedContent: draft.content });
  await vi.waitFor(() => expect(mocks.store).toHaveBeenLastCalledWith("initial", 2, []));
});

it("keeps recovery available until the host acknowledges an explicit discard", async () => {
  mocks.begin.mockResolvedValue({ lease: "lease", drafts: [draft] });
  let acknowledge!: (accepted: boolean) => void;
  mocks.store.mockReturnValue(new Promise<boolean>((resolve) => { acknowledge = resolve; }));
  openFolder();
  await vi.waitFor(() => expect(useStore.getState().draftRecoveryPending).toHaveLength(1));

  const discarding = useStore.getState().discardDraftRecovery();
  expect(useStore.getState()).toMatchObject({ draftRecoveryPending: [draft], draftRecoveryWorking: true });
  acknowledge(true);
  await discarding;
  expect(useStore.getState()).toMatchObject({ draftRecoveryPending: [], draftRecoveryWorking: false });
});

it("reattaches a failed transition without offering a duplicate of a live dirty tab", async () => {
  mocks.begin.mockResolvedValueOnce({ lease: "first", drafts: [] }).mockResolvedValueOnce({ lease: "second", drafts: [draft] });
  const tab: Tab = {
    instanceId: 1, path: draft.path, name: draft.path, kind: "file", language: "plaintext",
    revision: draft.revision, content: draft.content, savedContent: "disk text", encoding: "utf-8", binary: false, tooLarge: false,
  };
  openFolder([tab]);
  await vi.waitFor(() => expect(mocks.store).toHaveBeenCalledWith("first", 1, [draft]));
  useStore.setState({ workspaceInstanceId: 102, workspaceTransitioning: true });
  useStore.setState({ workspaceTransitioning: false });
  await vi.waitFor(() => expect(mocks.store).toHaveBeenLastCalledWith("second", 1, [draft]));
  expect(useStore.getState().draftRecoveryPending).toHaveLength(0);
  expect(useStore.getState().tabs).toEqual([tab]);
});
