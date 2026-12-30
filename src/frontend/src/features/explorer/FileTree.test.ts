// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useStore } from "../../state/store";
import type { State } from "../../state/storeTypes";
import type { Entry } from "../../api/services";
import { reconcileRenameState, reconcileDeleteState } from "../../state/reconcile";
import FileTree from "./FileTree";

const listDir = vi.hoisted(() => vi.fn(async (): Promise<Entry[]> => []));
vi.mock("../../api/services", () => ({
  Workspace: { ListDir: listDir },
  Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));

let host: HTMLDivElement;
let root: Root;
let resize: () => void;
const disconnect = vi.fn();
const entry = (path: string, isDir = false): Entry => ({ path, name: path, isDir, size: 0, modTime: 0 });
const files = (count: number) => Array.from({ length: count }, (_, i) => entry(`file-${i}`));
const update = async (state: Partial<State>) => {
  await act(async () => useStore.setState(state));
};
const key = async (value: string) => {
  await act(async () => host.querySelector("[role=tree]")!.dispatchEvent(new KeyboardEvent("keydown", { key: value, bubbles: true })));
};

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  });
  disconnect.mockClear();
  listDir.mockClear();
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceInstanceId: 1 }, true);
  host = document.createElement("div");
  Object.defineProperty(host, "clientHeight", { value: 220, configurable: true });
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

it.each(["loading", "empty", "populated"])("attaches scrolling after a %s listing and reattaches across folder switches", async (initial) => {
  await update({ childrenByPath: initial === "populated" ? { "": files(220) } : initial === "empty" ? { "": [] } : {}, loadingPath: { "": initial === "loading" } });
  await act(async () => root.render(createElement(FileTree)));
  await update({ childrenByPath: { "": files(220) }, loadingPath: {} });
  await act(async () => { host.scrollTop = 4620; host.dispatchEvent(new Event("scroll")); });
  expect(host.textContent).toContain("file-219");
  await update({ childrenByPath: {}, loadingPath: { "": true } });
  expect(disconnect).toHaveBeenCalledTimes(1);
  // An existing scroll position must be read when the replacement tree attaches.
  host.scrollTop = 2200;
  await update({ childrenByPath: { "": files(220) }, loadingPath: {} });
  expect(host.textContent).toContain("file-100");
  Object.defineProperty(host, "clientHeight", { value: 440 });
  await act(async () => resize());
  expect(host.textContent).toContain("file-119");
  await update({ childrenByPath: { "": files(3) } });
  expect(host.scrollTop).toBe(0);
  expect(host.textContent).toContain("file-0");
  expect(host.textContent).toContain("file-2");
});

it("renders the keyboard-selected last row immediately without requiring a browser scroll event", async () => {
  await update({ childrenByPath: { "": files(220) } });
  await act(async () => root.render(createElement(FileTree)));
  await key("End");
  expect(useStore.getState().selectedPath).toBe("file-219");
  expect(host.querySelector("[aria-selected=true]")?.textContent).toBe("file-219");
});

it.each(["constructor", "__proto__", "toString", "valueOf", "hasOwnProperty"])("expands, loads and collapses the own path %s with keyboard navigation", async (path) => {
  const child = entry(`${path}/child`);
  listDir.mockResolvedValueOnce([child]);
  await update({ childrenByPath: { "": [entry(path, true)] }, selectedPath: path });
  await act(async () => root.render(createElement(FileTree)));
  expect(host.querySelector("[role=treeitem]")?.getAttribute("aria-expanded")).toBe("false");
  expect(host.querySelector(".spin")).toBeNull();
  await key("ArrowLeft");
  expect(listDir).not.toHaveBeenCalled();
  await key("ArrowRight");
  expect(listDir).toHaveBeenCalledWith(path);
  expect(Object.hasOwn(useStore.getState().childrenByPath, path)).toBe(true);
  expect(host.textContent).toContain(child.name);
  await key("ArrowRight");
  expect(useStore.getState().selectedPath).toBe(child.path);
  await key("ArrowLeft");
  expect(useStore.getState().selectedPath).toBe(path);
  await key("ArrowLeft");
  expect(host.querySelector("[role=treeitem]")?.getAttribute("aria-expanded")).toBe("false");
  expect(host.textContent).not.toContain(child.name);
  await key("ArrowRight");
  expect(host.textContent).toContain(child.name);
  expect(listDir).toHaveBeenCalledTimes(1);
  await act(async () => host.querySelector<HTMLElement>("[role=treeitem]")!.click());
  expect(host.querySelector("[role=treeitem]")?.getAttribute("aria-expanded")).toBe("false");
});

it("preserves an own __proto__ listing through rename and unrelated deletion", () => {
  const state: State = {
    ...useStore.getState(),
    childrenByPath: { "": [entry("folder", true)], folder: [entry("folder/child")] },
    expanded: { folder: true },
    loadingPath: { folder: false },
  };
  const renamed = { ...state, ...reconcileRenameState(state, "folder", "__proto__") };
  expect(Object.hasOwn(renamed.childrenByPath, "__proto__")).toBe(true);
  expect(renamed.childrenByPath["__proto__"][0].path).toBe("__proto__/child");
  expect(Object.hasOwn(renamed.expanded, "__proto__")).toBe(true);
  const deleted = reconcileDeleteState(renamed, "other").patch;
  expect(Object.hasOwn(deleted.childrenByPath!, "__proto__")).toBe(true);
  expect(deleted.childrenByPath!["__proto__"][0].path).toBe("__proto__/child");
});
