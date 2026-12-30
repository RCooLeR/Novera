// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import type { ITheme, ITerminalOptions } from "@xterm/xterm";
import { expect, it, vi } from "vitest";
import type { ResolvedTheme } from "../../lib/theme";
import { useStore } from "../../state/store";
import TerminalView from "./TerminalView";

interface TerminalOutput {
  data?: string;
  exited?: boolean;
  code?: number;
}

const mocks = vi.hoisted(() => ({
  theme: "light" as ResolvedTheme,
  created: vi.fn<(terminal: { options: ITerminalOptions; modes: { bracketedPasteMode: boolean } }) => void>(),
  openExternal: vi.fn(async () => {}),
  dispose: vi.fn(),
  start: vi.fn(async () => "pty-1"),
  close: vi.fn(async () => {}),
  resize: vi.fn(async () => {}),
  write: vi.fn(),
  paste: vi.fn(),
  writeInput: vi.fn<(session: string, input: string) => Promise<void>>().mockResolvedValue(undefined),
  onData: vi.fn<(listener: (data: string) => void) => void>(),
  read: vi.fn(),
  pendingOutput: new Map<string, (output: TerminalOutput) => void>(),
}));

vi.mock("../../hooks/useResolvedTheme", () => ({ useResolvedTheme: () => mocks.theme }));
vi.mock("./terminalAttachment", () => ({ attachTerminalRenderer: async () => {} }));
vi.mock("../../api/services", () => ({
  Term: { Start: mocks.start, Close: mocks.close, Resize: mocks.resize, Write: mocks.writeInput, Read: mocks.read },
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: { OpenExternal: mocks.openExternal },
  errMessage: (error: unknown) => String(error),
}));
vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    cols = 80;
    rows = 24;
    options: ITerminalOptions;
    loadAddon = vi.fn();
    open = vi.fn();
    attachCustomKeyEventHandler = vi.fn();
    onData = mocks.onData;
    focus = vi.fn();
    writeln = vi.fn();
    dispose = mocks.dispose;
    write = mocks.write;
    paste = mocks.paste;
    modes = { bracketedPasteMode: false };

    constructor(options: ITerminalOptions) {
      this.options = options;
      mocks.created(this);
    }
  },
}));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: class { fit = vi.fn(); } }));
vi.mock("@xterm/addon-web-links", () => ({ WebLinksAddon: class {} }));

const ansiSlots = [
  "black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
  "brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite",
] as const satisfies readonly (keyof ITheme)[];

function mockReads() {
  mocks.read.mockReset();
  mocks.pendingOutput.clear();
  mocks.read.mockImplementation((id: string) => {
    const promise = new Promise<TerminalOutput>((resolve) => mocks.pendingOutput.set(id, resolve));
    return Object.assign(promise, { cancel: async () => mocks.pendingOutput.get(id)?.({ exited: true }) });
  });
}

it("applies both Daylight ANSI palettes while keeping the same terminal and PTY", async () => {
  mockReads();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  let resizeObserverCallback!: () => void;
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resizeObserverCallback = callback; }
    observe = vi.fn();
    disconnect = vi.fn();
  });
  const clientWidth = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
  const clientHeight = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(500);
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, root: "workspace", workspaceInstanceId: 1 }, true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  try {
    await act(async () => root.render(createElement(TerminalView)));
    expect(mocks.start).toHaveBeenCalledWith(80, 24);
    const terminal = mocks.created.mock.calls[0][0];
    const surface = host.querySelector(".term");
    expect(terminal.options.theme).toMatchObject({ background: "#ffffff", foreground: "#1c2430", selectionBackground: "#cfe0fb" });
    expect(ansiSlots.map((slot) => terminal.options.theme?.[slot])).toEqual([
      "#1c2430", "#b42318", "#1a7f37", "#8a4b00", "#0b5fd6", "#7a3e9d", "#0f6e7a", "#5f6b7b",
      "#4a5565", "#d92d20", "#1f7a3a", "#9a5b00", "#1a66e0", "#8a4fb5", "#12798a", "#0f1722",
    ]);

    mocks.theme = "dark";
    await act(async () => root.render(createElement(TerminalView)));
    expect(terminal.options.theme).toMatchObject({ background: "#151b24", foreground: "#d5dbe4", selectionBackground: "#264a7a" });
    expect(ansiSlots.map((slot) => terminal.options.theme?.[slot])).toEqual([
      "#0c1016", "#ff8a80", "#3ddc6a", "#f0b955", "#6ea8ff", "#c9a2f2", "#5fd4e6", "#d5dbe4",
      "#8591a3", "#ffb0a8", "#7ee89a", "#f5c451", "#9cc4ff", "#dcc2f8", "#8fe3f0", "#f3f6fa",
    ]);

    mocks.theme = "light";
    await act(async () => root.render(createElement(TerminalView)));
    expect(terminal.options.theme?.background).toBe("#ffffff");
    expect(host.querySelector(".term")).toBe(surface);
    expect(mocks.created).toHaveBeenCalledOnce();
    expect(mocks.start).toHaveBeenCalledOnce();
    expect(mocks.close).not.toHaveBeenCalled();
    expect(mocks.dispose).not.toHaveBeenCalled();
    await act(async () => useStore.setState({ workspaceInstanceId: 2, workspaceTransitioning: true }));
    expect(host.querySelector(".term")).toBe(surface);
    expect(mocks.start).toHaveBeenCalledOnce();
    expect(mocks.close).not.toHaveBeenCalled();
    await act(async () => useStore.setState({ workspaceTransitioning: false }));
    clientWidth.mockReturnValue(0);
    clientHeight.mockReturnValue(0);
    resizeObserverCallback();
    expect(mocks.resize).not.toHaveBeenCalled();
    clientWidth.mockReturnValue(800);
    clientHeight.mockReturnValue(500);
    resizeObserverCallback();
    expect(mocks.resize).toHaveBeenCalledWith("pty-1", 80, 24);
    await act(async () => mocks.pendingOutput.get("pty-1")?.({ data: "b2s=" }));
    expect(mocks.write).toHaveBeenCalledWith(new Uint8Array([111, 107]), expect.any(Function));
    expect(mocks.read).toHaveBeenCalledOnce();
    await act(async () => { mocks.write.mock.calls.at(-1)?.[1](); });
    expect(mocks.read).toHaveBeenCalledTimes(2);

    const pasteEvent = new Event("paste", { bubbles: true, cancelable: true });
    Object.defineProperty(pasteEvent, "clipboardData", { value: { getData: () => "one\ntwo" } });
    await act(async () => surface?.dispatchEvent(pasteEvent));
    expect(pasteEvent.defaultPrevented).toBe(true);
    expect(mocks.paste).not.toHaveBeenCalled();
    const review = host.querySelector('[aria-label="Review multiline paste"]');
    const [cancelPaste, pasteLines] = Array.from(review?.querySelectorAll("button") ?? []);
    expect(document.activeElement).toBe(cancelPaste);
    await act(async () => pasteLines.click());
    expect(mocks.paste).toHaveBeenCalledWith("one\ntwo");
    expect(host.querySelector('[aria-label="Review multiline paste"]')).toBeNull();
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

it("serializes input writes and drops bytes queued for an exited shell", async () => {
  mockReads();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class { observe = vi.fn(); disconnect = vi.fn(); });
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(500);
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceInstanceId: 2 }, true);
  mocks.start.mockResolvedValueOnce("ordered-pty").mockResolvedValueOnce("replacement-pty");
  mocks.onData.mockClear();
  mocks.writeInput.mockClear();
  let resolveFirstWrite!: () => void;
  let resolveSecondWrite!: () => void;
  const firstWrite = new Promise<void>((resolve) => { resolveFirstWrite = resolve; });
  const secondWrite = new Promise<void>((resolve) => { resolveSecondWrite = resolve; });
  mocks.writeInput.mockReturnValueOnce(firstWrite).mockReturnValueOnce(secondWrite);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  try {
    await act(async () => root.render(createElement(TerminalView)));
    const input = mocks.onData.mock.calls[0][0];
    await act(async () => input("first"));
    expect(mocks.writeInput).toHaveBeenCalledExactlyOnceWith("ordered-pty", "first");

    await act(async () => { input("second"); input(" batch"); });
    expect(mocks.writeInput).toHaveBeenCalledTimes(1);
    await act(async () => resolveFirstWrite());
    expect(mocks.writeInput).toHaveBeenNthCalledWith(2, "ordered-pty", "second batch");

    await act(async () => input("discard after exit"));
    await act(async () => mocks.pendingOutput.get("ordered-pty")?.({ exited: true, code: 0 }));
    const restart = host.querySelector("button")!;
    expect(restart.textContent).toBe("Restart terminal");
    await act(async () => restart.click());
    await act(async () => { resolveSecondWrite(); input("new shell"); });
    expect(mocks.writeInput).toHaveBeenNthCalledWith(3, "replacement-pty", "new shell");
    expect(mocks.writeInput).toHaveBeenCalledTimes(3);
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

async function reviewTerminal(check: (host: HTMLDivElement) => Promise<void>) {
  mockReads();
  mocks.paste.mockClear();
  mocks.openExternal.mockClear();
  mocks.start.mockResolvedValue("review-pty");
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(500);
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, root: "workspace", workspaceInstanceId: 3 }, true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(TerminalView)));
    await check(host);
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
}
async function pasteInto(host: HTMLDivElement, text: string) {
  const event = new Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", { value: { getData: () => text } });
  await act(async () => host.querySelector(".term")!.dispatchEvent(event));
}

it.each([false, true])("reviews sanitized multiline pastes regardless of bracketed mode (%s)", async (mode) => {
  await reviewTerminal(async (host) => {
    mocks.created.mock.calls.at(-1)![0].modes.bracketedPasteMode = mode;
    await pasteInto(host, "safe\x1b[201~\r\nnext\x85");
    const review = host.querySelector('[aria-label="Review multiline paste"]')!;
    expect(review.textContent).toContain("Terminal control characters were removed");
    expect(review.querySelector("pre")?.textContent).toContain("safe[201~");
    expect(review.querySelector("pre")?.textContent).toContain("next");
    expect(mocks.paste).not.toHaveBeenCalled();
    const buttons = review.querySelectorAll("button");
    expect(document.activeElement).toBe(buttons[0]);
    await act(async () => buttons[1].click());
    expect(mocks.paste).toHaveBeenCalledExactlyOnceWith("safe[201~\r\nnext");
  });
});

it("reviews control-only single-line pastes and keeps ordinary single-line pastes immediate", async () => {
  await reviewTerminal(async (host) => {
    await pasteInto(host, "a\x00b");
    const review = host.querySelector('[aria-label="Review multiline paste"]')!;
    expect(review.querySelector("pre")?.textContent).toBe("ab");
    await act(async () => review.querySelector("button")!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
    expect(host.querySelector('[aria-label="Review multiline paste"]')).toBeNull();
    expect(mocks.paste).not.toHaveBeenCalled();
    await pasteInto(host, "one\ttwo");
    expect(mocks.paste).toHaveBeenCalledExactlyOnceWith("one\ttwo");
  });
});

it("shows the actual OSC link destination and requires explicit session-scoped navigation", async () => {
  await reviewTerminal(async (host) => {
    const activate = (uri: string, options: MouseEventInit = { ctrlKey: true, detail: 1 }) => {
      const terminal = mocks.created.mock.calls.at(-1)![0];
      return act(async () => terminal.options.linkHandler!.activate(new MouseEvent("click", options), uri,
        { start: { x: 1, y: 1 }, end: { x: 2, y: 1 } }));
    };
    await activate("https://evil.example/login", { detail: 1 });
    expect(host.querySelector('[aria-label="Review terminal link"]')).toBeNull();
    await activate("https://evil.example/login");
    let review = host.querySelector('[aria-label="Review terminal link"]')!;
    expect(review.querySelector("pre")?.textContent).toBe("https://evil.example/login");
    expect(mocks.openExternal).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(review.querySelector("button"));
    await act(async () => review.querySelector("button")!.click());
    expect(mocks.openExternal).not.toHaveBeenCalled();
    // A keyboard-generated activation can reach the same review without Ctrl.
    await activate("https://safe.example/path", { detail: 0 });
    review = host.querySelector('[aria-label="Review terminal link"]')!;
    await act(async () => review.querySelectorAll("button")[1].click());
    expect(mocks.openExternal).toHaveBeenCalledExactlyOnceWith("https://safe.example/path");
    await activate("https://another.example/path");
    review = host.querySelector('[aria-label="Review terminal link"]')!;
    await act(async () => useStore.setState({ workspaceTransitioning: true }));
    await act(async () => review.querySelectorAll("button")[1].click());
    expect(mocks.openExternal).toHaveBeenCalledTimes(1);
    await act(async () => mocks.pendingOutput.get("review-pty")?.({ exited: true, code: 0 }));
    expect(host.querySelector('[aria-label="Review terminal link"]')).toBeNull();
  });
});
