// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useStore, type ChatMsg } from "../../state/store";
import { ToolCard } from "./ToolCard";

vi.mock("../../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {},
  Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {}, errMessage: (error: unknown) => String(error),
}));
let host: HTMLDivElement;
let root: Root;
let intersections: ((entries: { isIntersecting: boolean; intersectionRatio: number }[]) => void)[];
const approve = vi.fn(async () => {});
const button = (label: string) => Array.from(host.querySelectorAll("button")).find((node) => node.textContent?.trim() === label)!;
const reachEnd = async () => act(async () => intersections.at(-1)!([{ isIntersecting: true, intersectionRatio: 1 }]));
const wait = async () => act(async () => vi.advanceTimersByTimeAsync(601));
const message = (length = 0): ChatMsg => {
  const identity = { runId: "run", callId: "call", tool: "run_command", expiresAt: "2033-01-01T10:00:00Z" };
  return { ...identity, id: "msg", role: "tool", content: "", approval: "pending", intentDigest: "a".repeat(64),
    intent: JSON.stringify({ version: 1, ...identity, workspaceRoot: "root", args: { command: "x".repeat(length) + "dangerous tail" } }),
  };
};
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("crypto", { subtle: { digest: vi.fn(async () => new Uint8Array(32).fill(170).buffer) } });
  intersections = [];
  vi.stubGlobal("IntersectionObserver", class {
    constructor(callback: typeof intersections[number]) { intersections.push(callback); }
    observe() {}
    disconnect() {}
  });
  approve.mockClear();
  useStore.setState({ ...useStore.getInitialState(), approveAgent: approve }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  useStore.setState(useStore.getInitialState(), true);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("keeps Deny available if the webview cannot verify page visibility", async () => {
  vi.stubGlobal("IntersectionObserver", undefined);
  await act(async () => root.render(createElement(ToolCard, { msg: message() })));
  await wait();
  expect(host.textContent).toContain("cannot verify the full request");
  expect(host.textContent).toContain("Exact approval JSON: Unicode escapes");
  expect(button("Allow").disabled).toBe(true);
  expect(button("Deny").disabled).toBe(false);
});

it("requires the actual final line on every page and prevents rapid Next or Allow clicks", async () => {
  await act(async () => root.render(createElement(ToolCard, { msg: message(8100) })));
  await wait();
  expect(button("Next").disabled).toBe(true);
  expect(button("Allow").disabled).toBe(true);
  await act(async () => intersections.at(-1)!([{ isIntersecting: true, intersectionRatio: 0.5 }]));
  expect(button("Next").disabled).toBe(true);
  await reachEnd();
  expect(button("Next").disabled).toBe(false);
  const oldIntersection = intersections.at(-1)!;
  await act(async () => button("Next").click());
  await act(async () => oldIntersection([{ isIntersecting: true, intersectionRatio: 1 }]));
  await wait();
  expect(button("Next").disabled).toBe(true);
  await reachEnd();
  await act(async () => button("Next").dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 2 })));
  expect(host.textContent).toContain("page 2 of 3");
  await act(async () => button("Next").click());
  await wait();
  expect(button("Allow").disabled).toBe(true);
  await reachEnd();
  expect(button("Allow").disabled).toBe(false);
  await act(async () => button("Allow").dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 2 })));
  expect(approve).not.toHaveBeenCalled();
  await act(async () => { button("Allow").click(); button("Allow").click(); });
  expect(approve).toHaveBeenCalledExactlyOnceWith("call", true, "a".repeat(64));
});

it("resets verification, page visibility and the delay when intent text changes even with the same digest", async () => {
  await act(async () => root.render(createElement(ToolCard, { msg: message() })));
  await wait();
  await reachEnd();
  expect(button("Allow").disabled).toBe(false);
  await act(async () => root.render(createElement(ToolCard, { msg: message(20) })));
  expect(button("Allow").disabled).toBe(true);
  await wait();
  expect(button("Allow").disabled).toBe(true);
  await reachEnd();
  expect(button("Allow").disabled).toBe(false);
});

it("keeps Deny available without scrolling or waiting for Allow", async () => {
  await act(async () => root.render(createElement(ToolCard, { msg: message(8100) })));
  expect(button("Allow").disabled).toBe(true);
  expect(button("Deny").disabled).toBe(false);
  await act(async () => button("Deny").click());
  expect(approve).toHaveBeenCalledExactlyOnceWith("call", false, "a".repeat(64));
});

it("labels stopped running tools as possibly completed rather than claiming cancellation undid their work", async () => {
  const msg = { ...message(), approval: "approved" as const, outcome: "canceled" as const, stoppedMayHaveCompleted: true };
  await act(async () => root.render(createElement(ToolCard, { msg })));
  expect(host.querySelector("summary")?.textContent).toBe("Stopped, may have completed");
});
