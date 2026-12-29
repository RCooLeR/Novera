// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { useStore } from "../../state/store";
import DbQueryView from "./DbQueryView";
import DatabasePanel from "./DatabasePanel";

const { openFile, query } = vi.hoisted(() => ({ openFile: vi.fn(), query: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({ Dialogs: { OpenFile: openFile } }));

vi.mock("../../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: { Query: query },
  Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));

const profile = {
  id: "local", name: "Fixture", kind: "sqlite", file: "/fixture.db",
  host: "", port: 0, database: "", user: "", sslMode: "", secretRef: "",
};

it("labels clipped SQLite values and keeps them out of CSV copy and export", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ dbProfiles: [profile] });
  useStore.getState().openDbQuery(profile.id);
  useStore.getState().patchDbQuery(profile.id, {
    result: {
      columns: ["content"], rows: [["prefix"]], rowCount: 1, elapsedMs: 1,
      truncated: true, truncationReason: "value_limit", clipped: [[true]], nulls: [[false]],
    },
  });
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(DbQueryView, { connId: profile.id })));
    expect(host.textContent).toContain("Some values are clipped");
    expect(host.querySelector('[title="View clipped cell"]')).not.toBeNull();
    expect(host.querySelector('button[title^="Copy CSV"], button[title^="Export CSV"]')).toBeNull();
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("chooses an existing SQLite file and submits an explicit save and test", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const save = vi.fn().mockResolvedValue(profile);
  const test = vi.fn().mockResolvedValue({ ok: true, message: "Connected" });
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ loadDbProfiles: vi.fn(), saveDbProfile: save, selectDb: vi.fn(), testDb: test });
  openFile.mockResolvedValue("/folder/fixture #1.sqlite");
  const host = document.createElement("div");
  const root = createRoot(host);
  const button = (label: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === label)!;
  try {
    await act(async () => root.render(createElement(DatabasePanel, { visible: true })));
    await act(async () => button("New connection").click());
    expect(button("Save").disabled).toBe(true);
    await act(async () => button("Browse…").click());
    expect(openFile).toHaveBeenCalledWith(expect.objectContaining({ AllowsMultipleSelection: false, CanChooseDirectories: false }));
    await act(async () => button("Save and test").click());
    expect(save).toHaveBeenCalledWith(expect.objectContaining({ kind: "sqlite", file: "/folder/fixture #1.sqlite", name: "fixture #1.sqlite" }));
    expect(test).toHaveBeenCalledWith(profile.id);
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("sends password removal only after the user checks the saved credential control", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const save = vi.fn().mockResolvedValue(null);
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ loadDbProfiles: vi.fn(), saveDbProfile: save, dbProfiles: [{ ...profile, kind: "postgres", file: "", secretRef: "owned" }] });
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(DatabasePanel, { visible: true })));
    await act(async () => host.querySelector<HTMLButtonElement>('[title="Edit"]')!.click());
    const remove = host.querySelector<HTMLInputElement>('[type="checkbox"]')!;
    expect(remove.checked).toBe(false);
    expect(host.querySelector('option[value="verify-full"]')).not.toBeNull();
    await act(async () => remove.click());
    expect(host.querySelector<HTMLInputElement>('[type="password"]')!.disabled).toBe(true);
    await act(async () => host.querySelector<HTMLButtonElement>(".db__formactions .btn--primary")!.click());
    expect(save).toHaveBeenCalledWith(expect.objectContaining({ removePassword: true, password: "" }));
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("keeps a connection draft when the user cancels a pending replacement", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ loadDbProfiles: vi.fn(), dbProfiles: [profile] });
  openFile.mockResolvedValueOnce("/folder/unsaved.sqlite");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const button = (label: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === label)!;

  try {
    await act(async () => root.render(createElement(DatabasePanel, { visible: true })));
    await act(async () => button("New connection").click());
    await act(async () => button("Browse…").click());
    await act(async () => host.querySelector<HTMLButtonElement>('[title="Edit"]')!.click());
    expect(host.querySelector('[role="dialog"]')?.textContent).toContain("Discard connection changes?");
    await act(async () => button("Keep editing").click());
    expect(host.querySelector<HTMLInputElement>('input[placeholder="Absolute file path"]')?.value).toBe("/folder/unsaved.sqlite");

    await act(async () => host.querySelector<HTMLButtonElement>('[title="Edit"]')!.click());
    await act(async () => button("Discard changes").click());
    expect(host.querySelector<HTMLInputElement>('input[placeholder="Absolute file path"]')?.value).toBe(profile.file);
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});

it("stops the actual bridge request and refuses a late result", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  useStore.setState(useStore.getInitialState(), true);
  useStore.setState({ dbProfiles: [profile] });
  useStore.getState().openDbQuery(profile.id);
  useStore.getState().setDbSql(profile.id, "SELECT 1");
  const cancel = vi.fn();
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => { finish = resolve; });
  query.mockReturnValue(Object.assign(pending, { cancel }));
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(DbQueryView, { connId: profile.id })));
    await act(async () => host.querySelector<HTMLButtonElement>(".btn--primary")!.click());
    await act(async () => host.querySelector<HTMLButtonElement>(".dbq__stop")!.click());
    expect(cancel).toHaveBeenCalledOnce();
    await act(async () => { finish(); await pending; });
    expect(host.textContent).toContain("Query stopped");
    expect(useStore.getState().dbHistory).toEqual({});
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("opens a connection with no query history and reacts to its first entry", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  useStore.setState(useStore.getInitialState(), true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const connId = "new-connection";

  try {
    await act(async () => root.render(createElement(DbQueryView, { connId })));
    const historyButton = host.querySelector<HTMLButtonElement>("[title='Query history']")!;
    expect(host.querySelector("textarea")).not.toBeNull();
    expect(historyButton.disabled).toBe(true);

    await act(async () => useStore.getState().pushDbHistory(connId, "SELECT 1"));
    expect(historyButton.disabled).toBe(false);
    await act(async () => historyButton.click());
    expect(host.querySelector(".dbq__historyitem")?.textContent).toBe("SELECT 1");
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});
