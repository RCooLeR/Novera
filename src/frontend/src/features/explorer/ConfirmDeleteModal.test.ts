// @vitest-environment jsdom
import { act, createElement, Fragment } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { useStore } from "../../state/store";
import ConfirmDeleteModal from "./ConfirmDeleteModal";
import FileContextMenu from "./FileContextMenu";

const remove = vi.hoisted(() => vi.fn(async () => {}));
vi.mock("../../api/services", () => ({
  Workspace: { PrepareDelete: vi.fn(async () => "review"), Delete: remove },
  Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));

it.each([
  { isDir: true, name: " folder", kind: "folder", scope: "all files and subfolders" },
  { isDir: false, name: " file.txt", kind: "file", scope: "deletes the file from disk" },
])("reviews the full path and scope before deleting a $kind", async ({ isDir, name, kind, scope }) => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  remove.mockClear();
  const rel = `data/${name}`;
  useStore.setState({
    ...useStore.getInitialState(),
    isOpen: true,
    workspaceInstanceId: 1,
    root: "C:\\work\\project",
    fileMenu: { x: 0, y: 0, name, rel, isDir },
    loadChildren: vi.fn(async () => {}),
    loadGitStatus: vi.fn(async () => {}),
    syncWatches: vi.fn(async () => true),
  }, true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  try {
    await act(async () => root.render(createElement(Fragment, null, createElement(FileContextMenu), createElement(ConfirmDeleteModal))));
    const deleteItem = Array.from(host.querySelectorAll<HTMLButtonElement>("[role='menuitem']"))
      .find((item) => item.textContent?.trim() === "Delete")!;
    await act(async () => deleteItem.click());

    const dialog = host.querySelector("[role='dialog']")!;
    expect(dialog.getAttribute("aria-label")).toBe(`Permanently delete ${kind}?`);
    expect(dialog.querySelector("code")?.textContent).toBe(`C:\\work\\project\\data\\${name}`);
    expect(dialog.textContent).toContain(scope);
    expect(remove).not.toHaveBeenCalled();

    const confirm = Array.from(dialog.querySelectorAll("button")).find((item) => item.textContent === `Delete ${kind}`)!;
    await act(async () => confirm.click());
    expect(remove).toHaveBeenCalledWith(rel, "review");
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});
