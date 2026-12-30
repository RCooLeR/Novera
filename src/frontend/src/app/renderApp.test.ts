// @vitest-environment jsdom
import { act } from "react";
import type { Root } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { clearRendererDiagnostics, readRendererDiagnostics } from "./rendererDiagnostics";
import { renderApp } from "./renderApp";

vi.mock("../App", () => ({ default: () => { throw new Error("private SQL path C:/data/password"); } }));
vi.mock("../features/terminal/terminalAttachment", () => ({ attachTerminalRenderer: async () => {} }));

it("contains a failure in App itself outside the pane boundaries and exposes only a fixed code", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  clearRendererDiagnostics();
  const log = vi.spyOn(console, "error");
  const host = document.createElement("div");
  host.id = "root";
  document.body.append(host);
  let root: Root | undefined;
  try {
    await act(async () => { root = renderApp(); });
    expect(host.querySelector("[role=alert]")?.textContent).toContain("application");
    expect(host.textContent).toContain("NVR-RENDER");
    expect(host.textContent).not.toMatch(/private|SQL|password/u);
    expect(readRendererDiagnostics().map((record) => record.code)).toEqual(["NVR-RENDER"]);
    expect(log).not.toHaveBeenCalled();
  } finally {
    await act(async () => root?.unmount());
    host.remove();
    clearRendererDiagnostics();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});
