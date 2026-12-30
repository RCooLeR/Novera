// @vitest-environment jsdom
import { afterEach, expect, it } from "vitest";
import { startRenderer } from "./rendererStartup";
import { clearRendererDiagnostics, readRendererDiagnostics } from "./rendererDiagnostics";

afterEach(() => {
  document.getElementById("root")?.remove();
  clearRendererDiagnostics();
});
const host = () => {
  const root = document.createElement("div");
  root.id = "root";
  root.textContent = "Starting Novera";
  document.body.append(root);
  return root;
};

it("keeps a safe startup surface if loading or evaluating the renderer entry fails", async () => {
  const root = host();
  const privateFailure = { get message() { throw new Error("Do not inspect startup failure payloads"); } };
  await startRenderer(async () => { throw privateFailure; });
  expect(root.querySelector("[role=alert]")?.textContent).toContain("NVR-STARTUP");
  expect(root.textContent).toContain("only in this window's memory");
  expect(root.textContent).not.toContain("payload");
  expect(readRendererDiagnostics().map((record) => record.code)).toEqual(["NVR-STARTUP"]);
});

it("leaves successful startup to the renderer without replacing its content", async () => {
  const root = host();
  await startRenderer(async () => { root.textContent = "Workbench"; });
  expect(root.textContent).toBe("Workbench");
  expect(readRendererDiagnostics()).toEqual([]);
});

it("handles a synchronous entry failure even when the root element is missing", async () => {
  await expect(startRenderer(() => { throw new Error("private path"); })).resolves.toBeUndefined();
  expect(readRendererDiagnostics()[0].code).toBe("NVR-STARTUP");
});
