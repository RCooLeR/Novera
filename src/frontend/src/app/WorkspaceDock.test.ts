// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { selectPanelLayout, useStore, type Tab } from "../state/store";
import type { PanelLayout } from "../lib/ui/layoutSizing";
import WorkspaceDock from "./WorkspaceDock";
import { StatusNotice } from "./StatusBar";

vi.mock("../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: { Watch: vi.fn() },
  Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));
vi.mock("../features/editor/EditorPaneRouter", () => ({ default: () => createElement("div", { "data-editor": true }) }));
vi.mock("../features/terminal/TerminalView", () => ({ default: () => createElement("div", { "data-terminal": true }) }));
vi.mock("../features/problems", () => ({ ProblemsView: () => createElement("div", { "data-problems": true }) }));
vi.mock("../features/jobs", () => ({ JobsView: () => createElement("div", { "data-jobs": true }) }));

let host: HTMLDivElement;
let root: Root;
const togglePreset = vi.fn();
const toggleConversation = vi.fn();

function file(instanceId: number, path: string, content: string): Tab {
  return {
    instanceId, path, name: path.split("/").at(-1)!, content, savedContent: content,
    kind: "file", language: "go", revision: "1", binary: false, tooLarge: false, encoding: "utf-16le",
  };
}

async function render(overrides: Partial<PanelLayout> = {}) {
  const layout = { ...selectPanelLayout(useStore.getState()), ...overrides };
  await act(async () => root.render(createElement("div", null,
    createElement("div", { hidden: !layout.showWorkspace }, createElement(WorkspaceDock, {
      layout,
      onTogglePreset: togglePreset,
      onToggleConversation: toggleConversation,
    })),
    !layout.showWorkspace && createElement(StatusNotice),
  )));
  await act(async () => vi.dynamicImportSettled());
}

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  togglePreset.mockClear();
  toggleConversation.mockClear();
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceTrusted: true, workspaceInstanceId: 1 }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("shows the active file's metadata and wires the two workspace layout controls", async () => {
  const first = file(1, "internal/orders.go", "one\r\ntwo\r\n");
  const second = file(2, "internal/orders_test.go", "line\r\nline\n");
  useStore.setState({ tabs: [first, second], activePath: first.path });
  await render();

  const footer = host.querySelector(".workspace-dock__footer")!;
  expect(footer.querySelector(".breadcrumb")?.getAttribute("title")).toBe("internal/orders.go");
  expect(footer.textContent).toContain("Go");
  expect(footer.textContent).toContain("UTF-16 LE");
  expect(footer.textContent).toContain("CRLF");
  await act(async () => footer.querySelector<HTMLButtonElement>("[aria-haspopup='menu']")!.click());
  expect(footer.querySelector("[role='menu']")).not.toBeNull();
  await act(async () => host.querySelector<HTMLButtonElement>("[aria-label='Give the workspace more room']")!.click());
  expect(togglePreset).toHaveBeenCalledOnce();
  await act(async () => useStore.getState().setActive(second.path));
  expect(footer.textContent).toContain("Mixed EOL");
  expect(footer.querySelector("[role='menu']")).toBeNull();

  await act(async () => useStore.setState({ chat: [{ id: "pending", role: "tool", content: "", approval: "pending", callId: "1" }] }));
  await render({ showAssistant: false });
  const showConversation = host.querySelector<HTMLButtonElement>("[aria-label='Show conversation (approval pending)']")!;
  expect(showConversation.textContent).toBe("Conversation");
  await act(async () => showConversation.click());
  expect(toggleConversation).toHaveBeenCalledOnce();
});

it("preserves editor and terminal instances when the panel or workspace is hidden", async () => {
  await render();
  const editor = host.querySelector("[data-editor]");
  expect(editor).not.toBeNull();
  expect(host.querySelector("[data-terminal]")).toBeNull();
  await act(async () => host.querySelector<HTMLButtonElement>("[aria-label='Bottom panel']")!.click());
  await act(async () => vi.dynamicImportSettled());
  const terminal = host.querySelector("[data-terminal]");
  expect(terminal).not.toBeNull();

  const terminalTab = host.querySelector<HTMLButtonElement>("#workspace-panel-tab-terminal")!;
  await act(async () => terminalTab.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true })));
  expect(host.querySelector("#workspace-panel-tab-problems")?.getAttribute("aria-selected")).toBe("true");
  expect(terminal?.closest("[hidden]")?.id).toBe("workspace-panel-view-terminal");
  await act(async () => host.querySelector<HTMLButtonElement>("[aria-label='Close panel']")!.click());
  expect(host.querySelector("#workspace-bottom-panel")?.hasAttribute("hidden")).toBe(true);

  await act(async () => useStore.setState({ status: { message: "Could not save the file", kind: "error" } }));
  await render({ showWorkspace: false, singlePane: true });
  expect(host.querySelector("[data-editor]")).toBe(editor);
  expect(host.querySelector("[data-terminal]")).toBe(terminal);
  expect(host.querySelector("[role='alert']")?.textContent).toBe("Could not save the file");
  expect(host.querySelector("[role='alert']")?.closest("[hidden]")).toBeNull();

  await render();
  expect(host.querySelector("[data-editor]")).toBe(editor);
  expect(host.querySelector("[data-terminal]")).toBe(terminal);
});

it("reveals the selected editor tab after the available tab strip narrows", async () => {
  let onResize!: () => void;
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { onResize = callback; }
    observe() {}
    disconnect() {}
  });
  const first = file(1, "first.go", "");
  const second = file(2, "second.go", "");
  useStore.setState({ tabs: [first, second], activePath: second.path });
  await render();
  const strip = host.querySelector<HTMLElement>("[aria-label='Open editors']")!;
  const active = strip.querySelector<HTMLElement>("[aria-selected='true']")!.parentElement!;
  vi.spyOn(strip, "clientWidth", "get").mockReturnValue(100);
  vi.spyOn(strip, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 100, 40));
  vi.spyOn(active, "getBoundingClientRect").mockReturnValue(new DOMRect(90, 0, 60, 28));

  onResize();
  expect(strip.scrollLeft).toBe(50);
});

it("resizes the panel from its fitted height and stays within the viewport bounds", async () => {
  useStore.setState({ panelMounted: true, panelVisible: true, panelTab: "jobs", viewportHeight: 450, panelHeight: 640 });
  await render();
  const maximum = selectPanelLayout(useStore.getState()).maxPanelHeight;
  const splitter = host.querySelector<HTMLElement>("[aria-label='Resize bottom panel']")!;
  expect(splitter.getAttribute("aria-valuenow")).toBe(String(maximum));
  expect(useStore.getState().panelHeight).toBe(640);

  await act(async () => splitter.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })));
  expect(useStore.getState().panelHeight).toBe(maximum - 10);
  await render();
  await act(async () => splitter.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", bubbles: true })));
  expect(useStore.getState().panelHeight).toBe(selectPanelLayout(useStore.getState()).minPanelHeight);
});
