// @vitest-environment jsdom
import { act, createElement, useState } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { clearRendererDiagnostics, readRendererDiagnostics } from "../../app/rendererDiagnostics";
import RecoveryBoundary from "./RecoveryBoundary";

it("retries a failed pane, preserves healthy state and clears a failure on tab change", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  clearRendererDiagnostics();
  const host = document.createElement("div");
  const root = createRoot(host, { onCaughtError: () => {} });
  let broken = true;
  function Pane() {
    const [count, setCount] = useState(0);
    if (broken) throw new Error("private details");
    return createElement("button", { onClick: () => setCount(count + 1) }, String(count));
  }
  const render = (resetKey: number) => act(async () => {
    root.render(createElement(RecoveryBoundary, { label: "editor", resetKey, children: createElement(Pane) }));
  });
  try {
    await render(1);
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("Try again");
    expect(host.textContent).not.toContain("private details");
    expect(host.textContent).toContain("NVR-RENDER");
    expect(readRendererDiagnostics().map((record) => record.code)).toEqual(["NVR-RENDER"]);
    broken = false;
    await act(async () => host.querySelector("button")!.click());
    await act(async () => host.querySelector("button")!.click());
    await render(2);
    expect(host.textContent).toBe("1");
    broken = true;
    await render(2);
    expect(host.querySelector('[role="alert"]')).not.toBeNull();
    broken = false;
    await render(3);
    expect(host.textContent).toBe("0");
  } finally {
    await act(async () => root.unmount());
    clearRendererDiagnostics();
    vi.unstubAllGlobals();
  }
});
