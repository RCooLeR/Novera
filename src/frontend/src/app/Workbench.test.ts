// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Agent } from "../api/services";
import { selectPanelLayout, useStore } from "../state/store";
import Workbench from "./Workbench";

vi.mock("@wailsio/runtime", () => ({ Application: {} }));
vi.mock("../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Db: {}, Watcher: {}, Jobs: {},
  Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  Agent: { ApproveIntent: vi.fn(), ResetConversation: vi.fn() },
  errMessage: (error: unknown) => String(error),
}));
vi.mock("../features/editor/EditorPaneRouter", () => ({
  default: () => createElement("div", { "data-editor": true }),
}));
vi.mock("../features/search", () => ({
  Search: () => createElement("input", { "aria-label": "Search query" }),
}));

let host: HTMLDivElement;
let root: Root;
const state = useStore.getState;
const layout = () => selectPanelLayout(state());

async function resize(width: number, height: number) {
  vi.stubGlobal("innerWidth", width);
  vi.stubGlobal("innerHeight", height);
  await act(async () => { window.dispatchEvent(new Event("resize")); });
}

async function click(label: string) {
  const button = host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`);
  expect(button, label).not.toBeNull();
  await act(async () => button!.click());
}

beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("innerWidth", 1280);
  vi.stubGlobal("innerHeight", 820);
  useStore.setState({
    ...useStore.getInitialState(),
    isOpen: true, workspaceInstanceId: 1, root: "example", wsName: "Example", chatDraft: "unsent",
  }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(createElement(Workbench)));
  await act(async () => vi.dynamicImportSettled());
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

it("keeps the editor and draft mounted across presets, hidden panes and a layout reset", async () => {
  const editor = host.querySelector("[data-editor]");
  const composer = host.querySelector("textarea");
  expect(editor).not.toBeNull();
  expect(composer?.value).toBe("unsent");
  expect(layout()).toMatchObject({ sidebarWidth: 248, assistantWidth: 536, workspaceWidth: 496 });
  await click("Give the workspace more room");
  expect(layout()).toMatchObject({ assistantWidth: 344, workspaceWidth: 688 });
  await click("Hide conversation");
  expect(composer?.closest("[hidden]")?.id).toBe("conversation");
  await click("Hide sidebar (Ctrl+B)");
  expect(layout()).toMatchObject({ sidebarMode: "hidden", workspaceWidth: 1236 });
  await click("Show sidebar");
  await click("Show conversation");
  expect(layout().assistantWidth).toBe(344);

  await click("Application menu");
  const view = Array.from(host.querySelectorAll<HTMLButtonElement>(".appmenu__trigger"))
    .find((button) => button.textContent === "View");
  await act(async () => view!.click());
  const reset = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
    .find((button) => button.textContent === "Reset layout");
  await act(async () => reset!.click());
  expect(layout().assistantWidth).toBe(536);
  expect(host.querySelector("[data-editor]")).toBe(editor);
  expect(host.querySelector("textarea")).toBe(composer);
  expect(composer?.value).toBe("unsent");
  expect(Agent.ResetConversation).not.toHaveBeenCalled();
});

it("restores preferred sizes and keeps a sidebar form across the rail, drawer and Escape", async () => {
  await act(async () => {
    state().resizeSidebar(32);
    state().resizeAssistant(60);
    state().resizePanel(-190);
  });
  const preferred = layout();
  expect(preferred).toMatchObject({ sidebarWidth: 280, panelHeight: 380 });
  await click("Search");
  const input = host.querySelector<HTMLInputElement>('[aria-label="Search query"]')!;
  input.value = "keep this query";
  await click("Tasks");
  await resize(900, 500);
  expect(layout()).toMatchObject({ sidebarMode: "compact", sidebarWidth: 56 });
  expect(layout().assistantWidth).toBeLessThan(preferred.assistantWidth);
  expect(layout().panelHeight).toBeLessThan(preferred.panelHeight);
  await click("Search");
  expect(input.closest("[hidden]")).toBeNull();
  await act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
  expect(state().sidebarDrawerOpen).toBe(false);
  expect(document.activeElement?.getAttribute("aria-label")).toBe("Search");
  await click("Search");
  await resize(1280, 820);
  expect(state().sidebarDrawerOpen).toBe(false);
  expect(layout()).toEqual(preferred);
  expect(host.querySelector('[aria-label="Search query"]')).toBe(input);
  expect(input.value).toBe("keep this query");
});

it("cancels a hidden connection confirmation when the sidebar folds into the rail", async () => {
  const deleteDbProfile = vi.fn();
  await act(async () => useStore.setState({
    loadDbProfiles: vi.fn(), deleteDbProfile,
    dbProfiles: [{
      id: "preview", name: "Preview", kind: "sqlite", file: "preview.sqlite",
      host: "", port: 0, database: "", user: "", sslMode: "", secretRef: "", password: "",
    }],
  }));
  await click("Database");
  await act(async () => host.querySelector<HTMLButtonElement>('button[title="Delete"]')!.click());
  expect(host.querySelector('[aria-modal="true"]')?.textContent).toContain("Delete connection");
  await resize(900, 600);
  expect(host.querySelector('[aria-modal="true"]')).toBeNull();
  await click("Database");
  expect(host.querySelector('[aria-modal="true"]')).toBeNull();
  expect(deleteDbProfile).not.toHaveBeenCalled();
});

it("can reveal an outstanding approval from the single-pane workspace without deciding it", async () => {
  await resize(600, 500);
  await act(async () => useStore.setState({
    chatStreaming: true, agentMode: true, workspaceTrusted: true,
    chat: [
      { id: "q", role: "user", content: "Review the import" },
      {
        id: "tool", role: "tool", content: "", tool: "run_command", args: '{"command":"go test"}',
        approval: "pending", callId: "request", intent: "review this command", intentDigest: "digest",
      },
    ],
  }));
  const review = host.querySelector('[data-pending="true"]');
  expect(review?.textContent).toContain("review this command");
  expect(host.querySelector("h1")?.textContent).toBe("Review the import");
  await click("Show workspace");
  expect(review?.closest("[hidden]")?.id).toBe("conversation");
  expect(host.querySelector("[data-editor]")?.closest("[hidden]")).toBeNull();
  await click("Show conversation (approval pending)");
  expect(host.querySelector('[data-pending="true"]')).toBe(review);
  expect(review?.closest("[hidden]")).toBeNull();
  expect(Agent.ApproveIntent).not.toHaveBeenCalled();
  expect(state().chat[1].approval).toBe("pending");
});
