// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { SettingsModel } from "../api/services";
import { useResolvedTheme } from "../hooks/useResolvedTheme";
import { useStore } from "../state/store";
import { useWorkspaceTrust } from "./workspaceTrust";
import Welcome from "./Welcome";

const mocks = vi.hoisted(() => {
  const media = Object.assign(new EventTarget(), { matches: false });
  Object.defineProperty(window, "matchMedia", { configurable: true, value: () => media });
  return { media, save: vi.fn(), load: vi.fn(), on: vi.fn(), emit: vi.fn(), off: vi.fn() };
});

vi.mock("@wailsio/runtime", () => ({ Application: {}, Events: { On: mocks.on, Emit: mocks.emit } }));
vi.mock("../features/editor", () => ({}));
vi.mock("../api/services", () => ({
  Settings: {
    Load: mocks.load, Save: mocks.save, LoadError: async () => "",
    GetLLMAPIKeyStatus: async () => ({ state: "missing" }),
  },
  Workspace: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {},
  BigFile: {}, SecretService: {}, Shell: {}, errMessage: (error: unknown) => String(error),
}));

function Screen() {
  useWorkspaceTrust();
  return createElement("main", { "data-theme": useResolvedTheme() }, createElement(Welcome));
}

let host: HTMLDivElement;
let root: Root;
let saved: SettingsModel;
const resolved = () => host.querySelector("main")?.dataset.theme;
const theme = () => host.querySelector<HTMLSelectElement>('select[aria-label="Theme"]')!;

async function choose(value: string) {
  await act(async () => {
    theme().value = value;
    theme().dispatchEvent(new Event("change", { bubbles: true }));
  });
}

async function changeSystem(dark: boolean) {
  await act(async () => {
    mocks.media.matches = dark;
    mocks.media.dispatchEvent(new Event("change"));
  });
}

beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.resetAllMocks();
  saved = {
    theme: "system", uiFontSize: 13, lastWorkspace: "", recentWorkspaces: ["C:\\work\\example"],
    editor: { fontSize: 13, tabSize: 4, wordWrap: false, minimap: true, theme: "novera-dark", formatOnSave: false },
    llm: { provider: "custom", baseURL: "", model: "", apiKeyRef: "", requestTimeoutSec: 1800 },
    agent: { maxToolOutputChars: 6000, stepBatch: 50, maxTotalSteps: 1000, historyWindowGroups: 8, commandTimeoutSec: 60 },
  };
  mocks.media.matches = false;
  mocks.load.mockImplementation(async () => saved);
  mocks.save.mockImplementation(async (next: SettingsModel) => { saved = next; });
  mocks.on.mockReturnValue(mocks.off);
  mocks.emit.mockResolvedValue(undefined);
  useStore.setState({ ...useStore.getInitialState(), settings: saved, recents: saved.recentWorkspaces }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(createElement(Screen)));
});

afterEach(async () => {
  await act(async () => root.unmount());
  useStore.getState().dismissStatus();
  host.remove();
  vi.unstubAllGlobals();
});

it("opens Settings and shows Recent before a folder or provider is configured", async () => {
  expect(host.textContent).toContain("No model selected");
  expect(host.querySelector(".welcome__recent span")?.textContent).toBe("example");
  const settings = Array.from(host.querySelectorAll("button")).find((button) => button.textContent?.trim() === "Settings");
  await act(async () => settings!.click());
  expect(useStore.getState()).toMatchObject({ isOpen: false, settingsOpen: true });
});

it("follows the OS until an explicit preference is saved, including a switch back to System", async () => {
  expect(resolved()).toBe("light");
  await changeSystem(true);
  expect(resolved()).toBe("dark");
  expect(mocks.save).not.toHaveBeenCalled();
  await choose("light");
  expect(saved.theme).toBe("light");
  expect(resolved()).toBe("light");
  await choose("dark");
  await changeSystem(false);
  expect(resolved()).toBe("dark");
  await choose("system");
  expect(resolved()).toBe("light");
  expect(saved.recentWorkspaces).toEqual(["C:\\work\\example"]);
});

it("restores the saved theme after an unsuccessful write", async () => {
  mocks.save.mockRejectedValueOnce(new Error("read only"));
  await choose("dark");
  expect(theme().value).toBe("system");
  expect(resolved()).toBe("light");
  expect(useStore.getState().status?.message).toContain("read only");
});

it("requests native confirmation once and ignores malformed decisions", async () => {
  await act(async () => {
    useStore.setState({ isOpen: true, root: "example" });
    useStore.getState().requestWorkspaceTrust();
  });
  const request = { requestId: useStore.getState().trustRequestId, root: "example" };
  expect(mocks.emit).toHaveBeenCalledWith("app:request-workspace-trust", request);
  expect(mocks.emit).toHaveBeenCalledOnce();
  const receive = mocks.on.mock.calls[0][1];
  await act(async () => receive({ data: { ...request, trusted: "yes" } }));
  expect(useStore.getState().trustRequestId).toBe(request.requestId);
  await act(async () => receive({ data: [{ ...request, trusted: false }] }));
  expect(useStore.getState()).toMatchObject({ trustRequestId: null, workspaceTrusted: false });
  expect(mocks.off).toHaveBeenCalledOnce();
});
