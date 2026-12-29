// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import BigFileView from "./BigFileView";
import type { ActiveBigFileJob } from "../../../lib/bigfile/bigFileJobState";

const api = vi.hoisted(() => ({
  OpenFile: vi.fn(), CloseFile: vi.fn(), GetWindow: vi.fn(), GetNextWindow: vi.fn(),
  GetTailWindow: vi.fn(), GetPrevWindow: vi.fn(), GetMatchWindow: vi.fn(),
  BeginSearchRequest: vi.fn(), FindNextRequest: vi.fn(), CancelSearch: vi.fn(),
  PrepareEditSession: vi.fn(), GetEditWindow: vi.fn(), GetDiffWindow: vi.fn(), ReleaseCleanEditSession: vi.fn(),
  DiscardEdits: vi.fn(), RefreshFile: vi.fn(), StageEdit: vi.fn(),
  GetStagingState: vi.fn(), SaveCopyViaDialog: vi.fn(), CancelJob: vi.fn(),
  ResolveLine: vi.fn(), BuildLineIndex: vi.fn(), SetViewerEncoding: vi.fn(), GetHexWindow: vi.fn(),
}));
const store = vi.hoisted(() => ({
  setLargeFileState: vi.fn(), reloadTab: vi.fn(), pendingTabClose: null,
  bigFileJob: null as ActiveBigFileJob | null,
}));
vi.mock("../../../api/services", () => ({ BigFile: api, errMessage: String }));
vi.mock("../../../state/store", () => ({
  useStore: Object.assign((select: (s: typeof store) => unknown) => select(store), { getState: () => store }),
}));

const page = (start: number, text: string, eof: boolean) => ({
  fileId: "file1", text, startByte: start, nextByte: start + text.length,
  atBof: start === 0, atEof: eof, approx: false, lineOffsets: [start], lineNumbers: [1],
});

let root: Root;
let host: HTMLDivElement;
let resize: () => void;

beforeEach(() => {
  store.bigFileJob = null;
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect() {}
  });
  vi.stubGlobal("requestAnimationFrame", () => 1);
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  api.OpenFile.mockResolvedValue({
    fileId: "file1", generation: 1, indexDeferred: false, size: 120000, binary: false, detected: "Text", editable: true, encoding: "UTF-8",
  });
  api.GetWindow.mockResolvedValue(page(0, "a".repeat(60000), false));
  api.GetNextWindow.mockResolvedValue(page(60000, "b".repeat(60000), true));
  api.GetStagingState.mockResolvedValue({ editCount: 0, netDelta: 0, savedCopy: false, resumeByte: 0 });
  api.SaveCopyViaDialog.mockResolvedValue({ mode: "copy", outputPath: "/edited.txt" });
  api.PrepareEditSession.mockResolvedValue({ editCount: 0, netDelta: 0 });
  api.GetEditWindow.mockResolvedValue(page(0, "abc", true));
  api.ReleaseCleanEditSession.mockResolvedValue({ editCount: 0, netDelta: 0 });
  api.DiscardEdits.mockResolvedValue({ editCount: 0, netDelta: 0 });
});

afterEach(async () => {
  await act(async () => root.unmount());
  vi.useRealTimers();
  host.remove();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

async function mount(sourceVersion = 0, staleOnDisk = false) {
  await act(async () => root.render(createElement(BigFileView, {
    abs: "/file", tabPath: "file", name: "file.txt", sourceVersion, staleOnDisk,
  })));
  return host.querySelector<HTMLDivElement>(".bfv__body")!;
}

async function enter(selector: string, value: string) {
  const input = host.querySelector<HTMLInputElement>(selector)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  });
}

const button = (text: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent === text)!;

async function typeDraft(text: string) {
  const input = host.querySelector("textarea")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

describe("windowed large-file viewer", () => {
  const recovered = { editCount: 1, netDelta: 2, resumeByte: 70000, savedCopy: false };

  it("shows ambiguous bytes in hex until the viewer encoding is selected", async () => {
    const meta = {
      fileId: "file1", generation: 7, size: 2, binary: false, detected: "Text", editable: false,
      encoding: "UTF-16", encodingConfidence: 0.52, encodingRequiresConfirmation: true, encodingOverride: "",
    };
    api.OpenFile.mockResolvedValueOnce(meta);
    api.GetHexWindow.mockResolvedValueOnce({
      fileId: "file1", startByte: 0, nextByte: 2, atBof: true, atEof: true,
      lines: [{ offset: 0, hex: "41 00", ascii: "A." }],
    });
    api.SetViewerEncoding.mockResolvedValueOnce({
      ...meta, generation: 8, encoding: "UTF-16LE", encodingOverride: "UTF-16LE", encodingRequiresConfirmation: false,
    });
    api.GetWindow.mockResolvedValueOnce({ ...page(0, "A", true), nextByte: 2 });
    const body = await mount();
    const select = host.querySelector<HTMLSelectElement>('[aria-label="Viewer encoding"]')!;
    expect(select.selectedOptions[0].textContent).toContain("52%");
    expect(body.textContent).toContain("41 00");
    expect(api.GetWindow).not.toHaveBeenCalled();
    expect(host.querySelector(".bfv__search")).toBeNull();
    await act(async () => {
      select.value = "UTF-16LE";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(api.SetViewerEncoding).toHaveBeenCalledWith("file1", 7, "UTF-16LE");
    expect(body.querySelector(".bfv__text")?.textContent).toBe("A");
    expect(host.querySelector(".bfv__search")).not.toBeNull();
    expect(host.querySelector<HTMLButtonElement>('[aria-label="Edit large file"]')?.disabled).toBe(true);
    expect(select.value).toBe("UTF-16LE");
    api.SetViewerEncoding.mockRejectedValueOnce(new Error("Close other views"));
    await act(async () => {
      select.value = "";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(api.SetViewerEncoding).toHaveBeenLastCalledWith("file1", 8, "");
    expect(select.value).toBe("UTF-16LE");
    expect(host.textContent).toContain("Close other views");
    expect(body.querySelector(".bfv__text")?.textContent).toBe("A");
  });

  it("asks before indexing remote storage and binds the scan to the displayed generation", async () => {
    api.OpenFile.mockResolvedValueOnce({
      fileId: "file1", generation: 4, indexDeferred: true, size: 120000,
      binary: false, detected: "Text", editable: true, encoding: "UTF-8",
    });
    await mount();
    expect(host.textContent).toContain("reads the entire file");
    expect(api.BuildLineIndex).not.toHaveBeenCalled();
    await act(async () => button("Build line index").click());
    expect(api.BuildLineIndex).toHaveBeenCalledWith("file1", 4);
    expect(host.textContent).toContain("Line index ready");
  });

  it("offers a failed index retry after a line lookup", async () => {
    api.ResolveLine.mockResolvedValueOnce({ indexFailed: true, exact: false });
    await mount();
    await enter(".bfv__goto", "20");
    await act(async () => button("Retry indexing").click());
    expect(api.BuildLineIndex).toHaveBeenCalledWith("file1", 1);
  });

  it("can reload a changed source without a watcher notification", async () => {
    api.GetWindow.mockRejectedValueOnce(new Error("opened source changed during the operation: detail"));
    api.RefreshFile.mockResolvedValueOnce({
      fileId: "file1", generation: 2, indexDeferred: false, size: 3,
      binary: false, editable: true, detected: "Text", encoding: "UTF-8",
    });
    await mount();
    expect(host.textContent).not.toContain("detail");
    api.GetWindow.mockResolvedValueOnce(page(0, "new", true));
    await act(async () => button("Reload from disk").click());
    expect(api.RefreshFile).toHaveBeenCalledWith("file1");
    expect(host.querySelector(".bfv__text")?.textContent).toBe("new");
  });

  it("restores staged state and marks the published revision clean", async () => {
    api.GetStagingState.mockResolvedValueOnce(recovered).mockResolvedValueOnce({ ...recovered, savedCopy: true });
    api.PrepareEditSession.mockResolvedValue(recovered);
    api.GetEditWindow.mockResolvedValue(page(70000, "abc", false));
    await mount();
    expect(host.textContent).toContain("1 unsaved edit");
    expect(host.querySelector<HTMLSelectElement>(".bfv__encoding")?.disabled).toBe(true);
    expect(store.setLargeFileState).toHaveBeenLastCalledWith("file", { dirty: true, sessionId: "file1" });
    await act(async () => button("Resume").click());
    expect(api.GetEditWindow).toHaveBeenCalledWith("file1", 70000, 262144);
    await act(async () => button("Save as copy…").click());
    expect(host.textContent).toContain("Saved as copy");
    expect(store.setLargeFileState).toHaveBeenLastCalledWith("file", { dirty: false, sessionId: "file1" });
    expect(api.DiscardEdits).not.toHaveBeenCalled();
    await typeDraft("fresh");
    expect(store.setLargeFileState).toHaveBeenLastCalledWith("file", { dirty: true, sessionId: "file1" });
  });

  it("stages the new byte length before advancing and compares the last edit after Done", async () => {
    api.GetStagingState.mockResolvedValueOnce(recovered);
    api.PrepareEditSession.mockResolvedValueOnce(recovered);
    api.GetEditWindow.mockResolvedValueOnce(page(70000, "abc", false))
      .mockResolvedValueOnce(page(70005, "next", true));
    api.StageEdit.mockResolvedValueOnce(recovered);
    api.GetDiffWindow.mockResolvedValueOnce({
      original: "abc", edited: "αβ!", originalStartByte: 70000, editedStartByte: 70000,
    });
    await mount();
    await act(async () => button("Resume").click());
    await typeDraft("αβ!");
    await act(async () => button("Later").click());
    expect(api.StageEdit).toHaveBeenCalledWith("file1", 70000, 3, "αβ!");
    expect(api.GetEditWindow).toHaveBeenLastCalledWith("file1", 70005, 262144);
    expect(host.querySelector("textarea")?.value).toBe("next");
    await act(async () => button("Done").click());
    await act(async () => {
      const details = host.querySelector("details")!;
      details.open = true;
      details.dispatchEvent(new Event("toggle"));
    });
    expect(api.GetDiffWindow).toHaveBeenCalledWith("file1", 70000, 262144);
    expect(host.querySelector(".bfv__comparison")?.textContent).toContain("αβ!");
  });

  it("can save the preceding revision without losing a rejected draft", async () => {
    vi.useFakeTimers();
    api.GetStagingState.mockResolvedValueOnce(recovered).mockResolvedValueOnce({ ...recovered, savedCopy: true });
    api.PrepareEditSession.mockResolvedValue(recovered);
    api.StageEdit.mockRejectedValueOnce(new Error("session limit"));
    await mount();
    await act(async () => button("Resume").click());
    await typeDraft("not yet staged");
    await act(async () => button("Save as copy…").click());
    expect(api.SaveCopyViaDialog).not.toHaveBeenCalled();
    await act(async () => button("Save staged edits only…").click());
    expect(api.StageEdit).toHaveBeenCalledTimes(1);
    expect(api.SaveCopyViaDialog).toHaveBeenCalledWith("file1");
    expect(host.querySelector("textarea")?.value).toBe("not yet staged");
    expect(host.textContent).toContain("draft is still unsaved");
    expect(store.setLargeFileState.mock.calls.at(-1)?.[1].dirty).toBe(true);
  });

  it.each([
    ["Prepare editing", "source-verification"],
    ["Save edited copy", "transform"],
    ["Build line index", "line-index"],
  ])("shows %s progress and cancels only the displayed job", async (title, kind) => {
    store.bigFileJob = { title, kind, fileId: "other", id: "job1", sequence: 1, total: 16, completed: 8, note: "checking" };
    await mount();
    expect(host.querySelector("progress")).toBeNull();
    store.bigFileJob = { ...store.bigFileJob, fileId: "file1" };
    await mount();
    expect(host.querySelector("progress")?.position).toBe(0.5);
    const cancel = button("Cancel");
    store.bigFileJob = { ...store.bigFileJob, id: "job2", sequence: 2 };
    await act(async () => cancel.click());
    expect(api.CancelJob).not.toHaveBeenCalled();
    await mount();
    await act(async () => button("Cancel").click());
    expect(api.CancelJob).toHaveBeenCalledWith("job2");
  });

  it("refreshes a clean edit window with new metadata after an external change", async () => {
    await mount();
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Edit large file"]')!.click());
    expect(host.querySelector("textarea")?.value).toBe("abc");
    api.RefreshFile.mockResolvedValue({
      fileId: "file1", generation: 2, indexDeferred: false, size: 3, binary: false, detected: "Text", editable: false, encoding: "UTF-16",
    });
    api.GetWindow.mockResolvedValue(page(0, "new", true));
    const body = await mount(1);
    expect(api.RefreshFile).toHaveBeenCalledWith("file1");
    expect(host.querySelector("textarea")).toBeNull();
    expect(body.textContent).toContain("new");
    expect(host.querySelector(".bfv__badge")?.textContent).toContain("UTF-16");
    expect(api.OpenFile).toHaveBeenCalledTimes(1);
  });

  it("offers staged recovery after a missed change notification instead of retrying save", async () => {
    api.GetStagingState.mockResolvedValueOnce(recovered);
    api.GetWindow.mockRejectedValueOnce(new Error("manual-edit source identity or content changed"));
    await mount();
    expect(button("Recover staged edits…")).toBeDefined();
    expect(button("Save as copy…").disabled).toBe(true);
    expect(button("Reload from disk").disabled).toBe(true);
    expect(button("Resume")).toBeUndefined();
    await enter(".bfv__goto", "101%");
    expect(button("Recover staged edits…")).toBeDefined();
    expect(button("Save as copy…").disabled).toBe(true);
    expect(api.DiscardEdits).not.toHaveBeenCalled();
  });

  it("keeps uncommitted text across a stale notification and confirms discard", async () => {
    vi.useFakeTimers();
    await mount();
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Edit large file"]')!.click());
    await typeDraft("draft");
    await mount(1, true);
    expect(host.querySelector("textarea")?.value).toBe("draft");
    expect(api.RefreshFile).not.toHaveBeenCalled();
    expect(button("Save as copy…").disabled).toBe(true);
    await act(async () => button("Discard").click());
    expect(api.DiscardEdits).not.toHaveBeenCalled();
    await act(async () => button("Discard all").click());
    expect(api.DiscardEdits).toHaveBeenCalledWith("file1");
    expect(store.reloadTab).toHaveBeenCalledWith("file");
  });

  it("marks a partial first row even when its line number is estimated", async () => {
    api.GetWindow.mockResolvedValueOnce({ ...page(500, "tail", true), approx: true, continuesLine: true });
    const body = await mount();
    expect(body.querySelector(".bfv__gutter")?.textContent).toContain("↳");
    expect(body.querySelector(".bfv__text")?.textContent).toBe("tail");
  });

  it("fills a short pane from the exact next byte without a scroll event", async () => {
    const body = await mount();
    Object.defineProperty(body, "clientHeight", { value: 600 });
    Object.defineProperty(body, "scrollHeight", { value: 50 });
    await act(async () => resize());
    expect(api.GetNextWindow).toHaveBeenCalledWith("file1", 60000, 65536);
    const text = Array.from(body.querySelectorAll(".bfv__text"), (el) => el.textContent).join("");
    expect(text).toBe("a".repeat(60000) + "b".repeat(60000));
    expect(body.textContent).toContain("End of file");
  });

  it("uses the final nonempty window when going to 100%", async () => {
    api.GetTailWindow.mockResolvedValue(page(119996, "tail", true));
    const body = await mount();
    await enter(".bfv__goto", "100%");
    expect(api.GetTailWindow).toHaveBeenCalledWith("file1", 65536);
    expect(body.textContent).toContain("tail");
    expect(body.textContent).not.toContain("Loading");
  });

  it("resumes a timed out request with a new ID and reveals a distant exact match", async () => {
    api.BeginSearchRequest.mockResolvedValueOnce("search1").mockResolvedValueOnce("search2");
    api.FindNextRequest.mockResolvedValueOnce({ timedOut: true, offset: 60000 })
      .mockResolvedValueOnce({ found: true, offset: 110000, length: 4, line: 1 });
    api.GetMatchWindow.mockResolvedValue({
      found: true, window: page(109744, "z".repeat(256) + "word", false), from: 256, to: 260,
    });
    const body = await mount();
    await enter(".bfv__search input", "word");
    expect(host.textContent).toContain("Search paused");
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Find next match"]')!.click());
    expect(api.FindNextRequest).toHaveBeenLastCalledWith("search2", "word", 60000, false, false, false);
    expect(body.querySelector(".bfv__match")?.textContent).toBe("word");
  });
});
