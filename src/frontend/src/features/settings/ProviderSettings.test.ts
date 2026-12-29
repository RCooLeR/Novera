// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { SettingsModel } from "../../api/services";
import { useStore } from "../../state/store";
import SettingsModal from "./SettingsModal";
import SettingsView from "./SettingsView";

const mocks = vi.hoisted(() => ({
  load: vi.fn(),
  retry: vi.fn(),
  reset: vi.fn(),
  clearIndex: vi.fn(),
  save: vi.fn(),
  keyStatus: vi.fn(),
  setKey: vi.fn(),
  deleteKey: vi.fn(),
  listModels: vi.fn(),
}));

vi.mock("../../api/services", () => ({
  Settings: {
    Load: mocks.load, RetryLoad: mocks.retry, Save: mocks.save, ResetUnreadableCredentials: mocks.reset,
    LoadError: async () => "", GetLLMAPIKeyStatus: mocks.keyStatus,
  },
  SecretService: { SetKey: mocks.setKey, DeleteKey: mocks.deleteKey },
  LLM: { ListModels: mocks.listModels },
  Workspace: {}, Git: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: { ClearIndexCache: mocks.clearIndex }, Shell: {},
  errMessage: (error: unknown) => error instanceof Error ? error.message : String(error),
}));

function settings(): SettingsModel {
  return {
    theme: "light",
    lastWorkspace: "",
    recentWorkspaces: [],
    uiFontSize: 13,
    editor: { fontSize: 13, tabSize: 4, wordWrap: false, minimap: true, theme: "novera-dark", formatOnSave: false },
    llm: { provider: "custom", baseURL: "https://prior.example/v1", model: "prior-model", apiKeyRef: "", requestTimeoutSec: 1800 },
    agent: { maxToolOutputChars: 6000, stepBatch: 50, maxTotalSteps: 1000, historyWindowGroups: 8, commandTimeoutSec: 60 },
  };
}

let persisted: SettingsModel;
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.resetAllMocks();
  persisted = settings();
  mocks.load.mockImplementation(async () => persisted);
  mocks.save.mockImplementation(async (next: SettingsModel) => { persisted = next; });
  mocks.keyStatus.mockImplementation(async () => ({ state: persisted.llm.apiKeyRef ? "verified" : "missing", message: "" }));
  mocks.deleteKey.mockImplementation(async () => { persisted = { ...persisted, llm: { ...persisted.llm, apiKeyRef: "" } }; });
  mocks.listModels.mockResolvedValue(["available-model"]);
  useStore.setState({ ...useStore.getInitialState(), settings: persisted, models: ["prior-model"], modelsLoaded: true }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  useStore.getState().dismissStatus();
  host.remove();
  vi.unstubAllGlobals();
});

function input(label: string) {
  return Array.from(host.querySelectorAll("label"))
    .find((item) => item.firstElementChild?.textContent?.startsWith(label))!.querySelector("input")!;
}

function button(label: string) {
  return Array.from(host.querySelectorAll("button")).find((item) => item.textContent?.trim() === label)!;
}

async function type(label: string, value: string) {
  const element = input(label);
  const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  await act(async () => {
    setValue.call(element, value);
    element.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

function chooseProvider(value: string) {
  return act(async () => {
    const select = host.querySelector("select")!;
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

it("uses a fresh provider draft and starts model discovery only against the saved endpoint", async () => {
  await act(async () => root.render(createElement(SettingsView)));
  expect(input("Model").list?.options[0].value).toBe("prior-model");

  await type("API key for saved destination", "unsaved-input-fixture");
  await chooseProvider("openai");
  expect(input("Base URL").value).toBe("https://api.openai.com/v1");
  expect(input("Model").value).toBe("");
  expect(input("Model").list).toBeNull();
  expect(input("API key for saved destination").value).toBe("");
  expect(button("Load models").disabled).toBe(true);

  await type("Base URL", "https://replacement.example/v1");
  await type("Model", "manual-model");
  await type("Request timeout", "600");
  await act(async () => input("Base URL").dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(mocks.save).not.toHaveBeenCalled();
  expect(mocks.setKey).not.toHaveBeenCalled();
  expect(mocks.listModels).not.toHaveBeenCalled();
  expect(useStore.getState().settings?.llm.baseURL).toBe("https://prior.example/v1");

  await act(async () => button("Save AI settings").click());
  expect(useStore.getState().settings?.llm).toMatchObject({
    provider: "openai", baseURL: "https://replacement.example/v1", model: "manual-model", requestTimeoutSec: 600,
  });
  expect(input("Model").list).toBeNull();
  await act(async () => button("Load models").click());
  expect(input("Model").list?.options[0].value).toBe("available-model");
  expect(input("Model").value).toBe("manual-model");
  expect(host.textContent).toContain("did not list this model");
});

it("allows the draft to survive explicit removal of the current provider credential", async () => {
  persisted = { ...persisted, llm: { ...persisted.llm, apiKeyRef: "fixture-handle" } };
  useStore.setState({ settings: persisted, llmAPIKeyStatus: "verified", llmAPIKeyAvailable: true });
  await act(async () => root.render(createElement(SettingsView)));
  await chooseProvider("ollama");
  expect(input("Base URL").value).toBe("http://localhost:11434/v1");
  expect(button("Save AI settings").disabled).toBe(true);
  expect(host.textContent).toContain("Remove the saved API key");

  await act(async () => button("Remove stored key").click());
  expect(mocks.deleteKey).not.toHaveBeenCalled();
  await act(async () => button("Remove key").click());
  expect(mocks.deleteKey).toHaveBeenCalledOnce();
  expect(mocks.save).not.toHaveBeenCalled();
  expect(input("Base URL").value).toBe("http://localhost:11434/v1");
  expect(button("Save AI settings").disabled).toBe(false);
});

it("protects typed credentials and provider edits from X, Escape and backdrop dismissal", async () => {
  useStore.getState().openSettings();
  await act(async () => root.render(createElement(SettingsModal)));
  await type("API key for saved destination", "unsaved-input-fixture");
  const close = host.querySelector<HTMLButtonElement>("[aria-label='Close settings']")!;
  const escape = () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true }));

  await act(async () => close.click());
  expect(host.textContent).toContain("Discard unsaved AI settings?");
  await vi.waitFor(() => expect(document.activeElement).toBe(button("Cancel")));
  await act(async () => button("Cancel").click());
  expect(input("API key for saved destination").value).toBe("unsaved-input-fixture");

  await type("Model", "draft-model");
  await act(async () => { escape(); });
  expect(host.textContent).toContain("Discard unsaved AI settings?");
  await act(async () => { escape(); });
  expect(host.textContent).not.toContain("Discard unsaved AI settings?");
  expect(input("Model").value).toBe("draft-model");

  await act(async () => {
    host.querySelector(".modal-overlay")!.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
  });
  expect(host.textContent).toContain("Discard unsaved AI settings?");
  await act(async () => button("Discard changes").click());
  expect(useStore.getState().settingsOpen).toBe(false);
  expect(mocks.save).not.toHaveBeenCalled();
  expect(mocks.setKey).not.toHaveBeenCalled();
});

it("keeps Settings open while a provider write is pending", async () => {
  useStore.setState({ settingsOpen: true, llmConfigSaving: true });
  await act(async () => root.render(createElement(SettingsModal)));
  expect(host.querySelector<HTMLButtonElement>("[aria-label='Close settings']")?.disabled).toBe(true);
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true }));
    host.querySelector(".modal-overlay")!.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
  });
  expect(useStore.getState().settingsOpen).toBe(true);
  expect(host.querySelector("[aria-labelledby='settings-title']")).not.toBeNull();
});

it("persists the interface and index choices and confirms cache clearing separately", async () => {
  mocks.clearIndex.mockResolvedValue(3);
  await act(async () => root.render(createElement(SettingsView)));
  const theme = host.querySelector<HTMLInputElement>('input[name="theme"][value="dark"]')!;
  await act(async () => theme.click());
  expect(persisted.theme).toBe("dark");
  const cache = Array.from(host.querySelectorAll("label"))
    .find((label) => label.textContent?.includes("Keep line indexes"))!.querySelector("input")!;
  await act(async () => cache.click());
  expect(persisted.disableIndexCache).toBe(true);
  await act(async () => button("Clear saved indexes").click());
  await act(async () => button("Cancel").click());
  expect(mocks.clearIndex).not.toHaveBeenCalled();
  await act(async () => button("Clear saved indexes").click());
  await act(async () => button("Clear indexes").click());
  expect(mocks.clearIndex).toHaveBeenCalledOnce();
  expect(host.textContent).toContain("Cleared 3 indexes.");
});

it("recovers the saved settings and drops stale models only after retry succeeds", async () => {
  useStore.setState({ settingsError: "Read failed" });
  mocks.retry.mockRejectedValueOnce(new Error("Still locked")).mockResolvedValue(undefined);
  await act(async () => root.render(createElement(SettingsView)));
  await act(async () => button("Retry").click());
  expect(host.textContent).toContain("Still locked");
  persisted = { ...persisted, theme: "dark" };
  await act(async () => button("Retry").click());
  expect(useStore.getState().settingsError).toBeNull();
  expect(useStore.getState().settings?.theme).toBe("dark");
  expect(useStore.getState().models).toEqual([]);
  expect(mocks.save).not.toHaveBeenCalled();
});

it("normalizes numeric fields without writing unchanged settings", async () => {
  persisted = { ...persisted, uiFontSize: 20, editor: { ...persisted.editor, fontSize: 28 } };
  useStore.setState({ settings: persisted });
  await act(async () => root.render(createElement(SettingsView)));
  for (const [label, expected] of [["UI font size", "20"], ["Font size", "28"]]) {
    await type(label, "100");
    await act(async () => input(label).dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
    expect(input(label).value).toBe(expected);
  }
  expect(mocks.save).not.toHaveBeenCalled();
});

it("confirms the full scope before backing up unreadable credentials and refreshing both consumers", async () => {
  const loadDbProfiles = vi.fn().mockResolvedValue(undefined);
  mocks.reset.mockResolvedValue("credentials-unreadable-fixture");
  useStore.setState({ llmAPIKeyStatus: "unavailable", credentialResetAvailable: true, loadDbProfiles });
  await act(async () => root.render(createElement(SettingsView)));
  await act(async () => button("Back up and reset credentials…").click());
  expect(host.textContent).toContain("database passwords");
  await act(async () => button("Cancel").click());
  expect(mocks.reset).not.toHaveBeenCalled();
  await act(async () => button("Back up and reset credentials…").click());
  await act(async () => button("Back up and reset").click());
  expect(mocks.reset).toHaveBeenCalledOnce();
  expect(mocks.deleteKey).not.toHaveBeenCalled();
  expect(loadDbProfiles).toHaveBeenCalledOnce();
  expect(useStore.getState().credentialResetAvailable).toBe(false);
  expect(host.textContent).toContain("credentials-unreadable-fixture");
});
