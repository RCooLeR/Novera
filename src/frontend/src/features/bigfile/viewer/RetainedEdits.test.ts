// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useStore } from "../../../state/store";
import { blockNativeClose } from "../../../state/sessionReview";
import RetainedEdits from "./RetainedEdits";

const api = vi.hoisted(() => ({
  AttachRenderer: vi.fn(), GetStagedEditRecovery: vi.fn(), DiscardEdits: vi.fn(),
}));
vi.mock("../../../api/services", () => ({
  BigFile: api, errMessage: String, Workspace: {}, Settings: {}, Agent: {}, Git: {}, LLM: {}, Db: {},
  Watcher: {}, Jobs: {}, Artifacts: {}, SecretService: {}, Shell: {},
}));

const edit = { fileId: "retained", path: "/offline/source.txt", revision: "v3", savedCopy: false };
let root: Root;
let host: HTMLDivElement;

beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.resetAllMocks();
  useStore.setState(useStore.getInitialState(), true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  api.AttachRenderer.mockResolvedValue([edit]);
  await useStore.getState().checkRetainedEdits();
  await act(async () => root.render(createElement(RetainedEdits)));
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

async function click(label: string) {
  const button = Array.from(document.querySelectorAll("button")).find((b) => b.textContent === label);
  await act(async () => button!.click());
}

it("recovers staged text without a workspace and requires confirmation before targeted discard", async () => {
  expect(host.textContent).toContain(edit.path);
  expect(blockNativeClose(useStore.getState())).toBe(true);
  api.GetStagedEditRecovery.mockResolvedValue({
    revision: "v3", index: 0, count: 1, offset: 0, nextOffset: 4, totalBytes: 4, sourceStart: 0, sourceEnd: 0, text: "keep",
  });
  await click("Recover staged edits…");
  expect(api.GetStagedEditRecovery).toHaveBeenCalledWith("retained", "v3", 0, 0);
  expect(document.querySelector("textarea")?.value).toBe("keep");
  await click("Close");
  await click("Discard…");
  await click("Cancel");
  expect(api.DiscardEdits).not.toHaveBeenCalled();
  await click("Discard…");
  await click("Discard permanently");
  expect(api.DiscardEdits).toHaveBeenCalledWith("retained", "v3");
  expect(host.textContent).toBe("");
  expect(blockNativeClose(useStore.getState())).toBe(false);
});

it("keeps the recovery path visible if a stale discard is refused", async () => {
  api.DiscardEdits.mockRejectedValueOnce(new Error("changed revision"));
  await click("Discard…");
  await click("Discard permanently");
  expect(host.textContent).toContain(edit.path);
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("changed revision");
  expect(blockNativeClose(useStore.getState())).toBe(true);
});
