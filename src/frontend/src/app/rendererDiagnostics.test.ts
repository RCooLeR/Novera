// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import {
  MAX_RENDERER_DIAGNOSTICS, clearRendererDiagnostics, installRendererDiagnostics,
  readRendererDiagnostics, recordRendererDiagnostic, type RendererDiagnosticCode,
} from "./rendererDiagnostics";

let uninstall: (() => void) | undefined;
afterEach(() => {
  uninstall?.();
  uninstall = undefined;
  clearRendererDiagnostics();
  document.getElementById("renderer-diagnostic-notice")?.remove();
  vi.restoreAllMocks();
});

it("captures global errors and rejected promises as fixed codes without reading their private payloads", () => {
  const log = vi.spyOn(console, "error");
  const storage = vi.spyOn(Storage.prototype, "setItem");
  uninstall = installRendererDiagnostics();
  const error = new ErrorEvent("error", { cancelable: true, message: "private SQL token C:/private/file", filename: "C:/private/file", error: new Error("private key") });
  const rejection = new Event("unhandledrejection", { cancelable: true });
  Object.defineProperty(rejection, "reason", { get() { throw new Error("Must not inspect the rejected payload"); } });
  window.dispatchEvent(error);
  window.dispatchEvent(rejection);
  expect(error.defaultPrevented).toBe(true);
  expect(rejection.defaultPrevented).toBe(true);
  expect(readRendererDiagnostics().map(({ code, operation }) => ({ code, operation }))).toEqual([
    { code: "NVR-ERROR", operation: "global-error" },
    { code: "NVR-REJECTION", operation: "unhandled-promise" },
  ]);
  expect(JSON.stringify(readRendererDiagnostics())).not.toMatch(/private|SQL|token|file|key/u);
  expect(document.body.textContent).toContain("NVR-REJECTION");
  expect(document.body.textContent).not.toContain("private");
  expect(document.querySelectorAll("#renderer-diagnostic-notice")).toHaveLength(1);
  expect(log).not.toHaveBeenCalled();
  expect(storage).not.toHaveBeenCalled();
  document.querySelector<HTMLButtonElement>("#renderer-diagnostic-notice button")!.click();
  expect(readRendererDiagnostics()).toEqual([]);
  expect(document.getElementById("renderer-diagnostic-notice")).toBeNull();
});

it("caps records, returns defensive copies and rejects arbitrary diagnostic strings", () => {
  for (let i = 0; i < MAX_RENDERER_DIAGNOSTICS + 10; i++) recordRendererDiagnostic("NVR-ERROR");
  recordRendererDiagnostic("private payload" as RendererDiagnosticCode);
  const records = readRendererDiagnostics();
  expect(records).toHaveLength(MAX_RENDERER_DIAGNOSTICS);
  expect(records.every((entry) => Number.isFinite(entry.timestamp) && entry.code === "NVR-ERROR")).toBe(true);
  records[0].code = "NVR-STARTUP";
  records.pop();
  expect(readRendererDiagnostics()).toHaveLength(MAX_RENDERER_DIAGNOSTICS);
  expect(readRendererDiagnostics()[0].code).toBe("NVR-ERROR");
});

it("removes capture listeners when disposed", () => {
  installRendererDiagnostics()();
  window.dispatchEvent(new Event("unhandledrejection", { cancelable: true }));
  expect(readRendererDiagnostics()).toEqual([]);
});
