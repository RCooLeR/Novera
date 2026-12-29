// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import StagedEditRecovery from "./StagedEditRecovery";

const getPage = vi.hoisted(() => vi.fn());
const write = vi.hoisted(() => vi.fn());
vi.mock("../../../api/services", () => ({ BigFile: { GetStagedEditRecovery: getPage }, errMessage: String }));
vi.mock("../../../lib/ui/clipboard", () => ({ writeClipboardText: write }));

const first = {
  index: 0, count: 2, revision: "session:1", sourceStart: "9007199254740993", sourceEnd: "9007199254740995",
  offset: 0, nextOffset: 5, totalBytes: 8, text: "🙂\n",
};
let root: Root;
let host: HTMLDivElement;
beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("requestAnimationFrame", () => 1);
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(createElement(StagedEditRecovery, { fileId: "file" })));
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.resetAllMocks();
});

async function click(label: string) {
  const button = Array.from(document.querySelectorAll("button")).find((item) => item.textContent === label)!;
  await act(async () => button.click());
}

describe("staged edit recovery", () => {
  it("copies exact text and deletion ranges and pins every page of navigation", async () => {
    getPage.mockResolvedValueOnce(first)
      .mockResolvedValueOnce({ ...first, offset: 5, nextOffset: 8, text: " x " })
      .mockResolvedValueOnce({ ...first, index: 1, sourceStart: "20", sourceEnd: "23", nextOffset: 0, totalBytes: 0, text: "" })
      .mockResolvedValueOnce({ ...first, offset: 5, nextOffset: 8, text: " x " })
      .mockResolvedValueOnce(first);
    expect(getPage).not.toHaveBeenCalled();
    await click("Recover staged edits…");
    expect(document.body.textContent).toContain("[9007199254740993, 9007199254740995)");
    await click("Copy this part");
    expect(write).toHaveBeenLastCalledWith("🙂\n");
    await click("Next part");
    await click("Copy this part");
    expect(write).toHaveBeenLastCalledWith(" x ");
    await click("Next change");
    expect(document.querySelector("textarea")).toBeNull();
    expect(document.body.textContent).toContain("Delete [20, 23)");
    await click("Copy with offsets");
    expect(JSON.parse(write.mock.lastCall![0])).toEqual({
      sourceStart: "20", sourceEnd: "23", offset: 0, nextOffset: 0, totalBytes: 0, text: "",
    });
    await click("Previous");
    await click("Previous");
    expect(getPage.mock.calls).toEqual([
      ["file", "", 0, 0], ["file", first.revision, 0, 5], ["file", first.revision, 1, 0],
      ["file", first.revision, 0, 5], ["file", first.revision, 0, 0],
    ]);
    await click("Close");
    expect(document.querySelector("[role=dialog]")).toBeNull();
  });

  it("keeps text selectable on clipboard failure and clears it when the revision changes", async () => {
    getPage.mockResolvedValueOnce({ ...first, totalBytes: 5 }).mockRejectedValueOnce(new Error("staged edits changed"));
    write.mockRejectedValueOnce(new Error("clipboard denied"));
    await click("Recover staged edits…");
    await click("Copy staged text");
    expect(document.querySelector("[role=alert]")?.textContent).toContain("clipboard denied");
    expect(document.querySelector("textarea")?.value).toBe(first.text);
    await click("Next change");
    expect(document.querySelector("textarea")).toBeNull();
    expect(document.querySelector("[role=alert]")?.textContent).toContain("staged edits changed");
    expect(write).toHaveBeenCalledTimes(1);
  });

  it("drops late replies when switching files", async () => {
    let resolve!: (value: typeof first) => void;
    getPage.mockReturnValueOnce(new Promise<typeof first>((done) => { resolve = done; }));
    await click("Recover staged edits…");
    await act(async () => root.render(createElement(StagedEditRecovery, { fileId: "new" })));
    await act(async () => resolve(first));
    expect(document.querySelector("[role=dialog]")).toBeNull();
    expect(write).not.toHaveBeenCalled();
  });
});
