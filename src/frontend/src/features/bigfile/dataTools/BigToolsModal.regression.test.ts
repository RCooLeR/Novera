// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ActiveBigFileJob } from "../../../lib/bigfile/bigFileJobState";
import BigToolsModal from "./BigToolsModal";

const api = vi.hoisted(() => ({
  OpenFile: vi.fn(), CloseFile: vi.fn(), SqlAnalyze: vi.fn(),
  SqlReshapeInsertsViaDialog: vi.fn(), SqlSampleFixtureViaDialog: vi.fn(),
  CancelJob: vi.fn(), GetJobSnapshot: vi.fn(),
}));
const store = vi.hoisted(() => ({
  dataTools: { rel: "synthetic.sql" }, root: "/synthetic",
  closeDataTools: vi.fn(), setStatus: vi.fn(), refreshTree: vi.fn(),
  applyBigFileJobEvent: vi.fn(), bigFileJob: null as ActiveBigFileJob | null,
}));
vi.mock("../../../api/services", () => ({ BigFile: api, errMessage: (error: unknown) => error instanceof Error ? error.message : String(error) }));
vi.mock("../../../state/store", () => ({
  useStore: Object.assign((select: (state: typeof store) => unknown) => select(store), { getState: () => store }),
}));
vi.mock("../../../state/slices/toolsSlice", () => ({
  checkDataToolSession: vi.fn().mockResolvedValue(undefined), dataToolSourceProblem: () => "",
}));
vi.mock("../../../hooks/useDialogFocus", () => ({ useDialogFocus: () => ({ current: null }) }));

let root: Root;
let host: HTMLDivElement;

beforeEach(() => {
  vi.resetAllMocks();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  store.bigFileJob = null;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  api.OpenFile.mockResolvedValue({ fileId: "sql1", size: 128, encoding: "UTF-8", detected: "SQL", binary: false });
  api.CloseFile.mockResolvedValue(undefined);
  api.SqlAnalyze.mockResolvedValue({ tables: [{ name: "t", createOffset: 0, insertOffset: 32, bytes: 128 }] });
  api.SqlReshapeInsertsViaDialog.mockResolvedValue({ outputPath: "", recordsRead: 0, recordsWritten: 0, note: "" });
  api.SqlSampleFixtureViaDialog.mockResolvedValue({ outputPath: "", recordsRead: 0, recordsWritten: 0, note: "" });
  api.CancelJob.mockResolvedValue(undefined);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

async function render() {
  await act(async () => root.render(createElement(BigToolsModal)));
}

function control<T extends HTMLElement>(label: string): T {
  const element = host.querySelector<T>(`[aria-label="${label}"]`);
  if (!element) throw new Error(`Missing control: ${label}`);
  return element;
}

async function enter(label: string, value: string) {
  const input = control<HTMLInputElement>(label);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  return input;
}

async function click(label: string) {
  await act(async () => control<HTMLButtonElement>(label).click());
}

async function multiRowMode() {
  await act(async () => {
    const select = control<HTMLSelectElement>("INSERT reshape mode");
    select.value = "multi";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}

it("FEBF-06 keeps partially typed batch and fixture counts and refuses invalid submissions", async () => {
  await render();
  await click("Analyze SQL dump");
  await multiRowMode();
  for (const [field, button] of [["Rows per reshaped INSERT", "Run SQL INSERT reshape"], ["Fixture rows per table", "Create SQL sample fixture"]]) {
    for (const value of ["", "0", "2.5", "10001"]) {
      const input = await enter(field, value);
      expect(input.value).toBe(value);
      expect(control<HTMLButtonElement>(button).disabled).toBe(true);
      await click(button);
    }
    for (const value of ["", "1", "10"]) {
      expect((await enter(field, value)).value).toBe(value);
    }
    expect(control<HTMLButtonElement>(button).disabled).toBe(false);
  }
  expect(api.SqlReshapeInsertsViaDialog).not.toHaveBeenCalled();
  expect(api.SqlSampleFixtureViaDialog).not.toHaveBeenCalled();
  await click("Run SQL INSERT reshape");
  await click("Create SQL sample fixture");
  expect(api.SqlReshapeInsertsViaDialog).toHaveBeenCalledWith("sql1", "multi", 10);
  expect(api.SqlSampleFixtureViaDialog).toHaveBeenCalledWith("sql1", 10);
});

it("FEBF-07 retains entered SQL parameters during analysis, completion and re-analysis", async () => {
  await render();
  await multiRowMode();
  const values = {
    "Rows per reshaped INSERT": "21", "Fixture rows per table": "7",
    "Find SQL text": "synthetic needle", "Replace SQL text with": "synthetic replacement",
  };
  const inputs = new Map<string, HTMLInputElement>();
  for (const [label, value] of Object.entries(values)) inputs.set(label, await enter(label, value));
  for (const label of ["Analyze SQL dump", "Re-analyze SQL dump"]) {
    const analysis = deferred<{ tables: { name: string; createOffset: number; insertOffset: number; bytes: number }[] }>();
    api.SqlAnalyze.mockReturnValueOnce(analysis.promise);
    await click(label);
    for (const [field, value] of Object.entries(values)) {
      expect(control<HTMLInputElement>(field)).toBe(inputs.get(field));
      expect(control<HTMLInputElement>(field).value).toBe(value);
    }
    await act(async () => analysis.resolve({ tables: [{ name: "t", createOffset: 0, insertOffset: 32, bytes: 128 }] }));
    for (const [field, value] of Object.entries(values)) expect(control<HTMLInputElement>(field).value).toBe(value);
  }
});

it("FEBF-08 keeps selection releases over the backdrop open and dismisses on a fresh backdrop press", async () => {
  await render();
  const input = await enter("Find SQL text", "select this synthetic text");
  const overlay = host.querySelector(".modal-overlay")!;
  input.setSelectionRange(0, 6);
  await act(async () => {
    input.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    overlay.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
    overlay.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  });
  expect(store.closeDataTools).not.toHaveBeenCalled();
  expect(input.value).toBe("select this synthetic text");
  await act(async () => overlay.dispatchEvent(new MouseEvent("mousedown", { bubbles: true })));
  expect(store.closeDataTools).toHaveBeenCalledOnce();
});

it("FEBF-05 clears prior success and cancellation progress when a transform finishes cancelled", async () => {
  await render();
  api.SqlReshapeInsertsViaDialog.mockResolvedValueOnce({ outputPath: "/synthetic-copy.sql", recordsRead: 1, recordsWritten: 1, note: "saved" });
  await click("Run SQL INSERT reshape");
  expect(host.querySelector(".bigtools__ok")?.textContent).toContain("synthetic-copy.sql");
  const operation = deferred<never>();
  api.SqlReshapeInsertsViaDialog.mockReturnValueOnce(operation.promise);
  await click("Run SQL INSERT reshape");
  store.bigFileJob = { id: "job1", sequence: 1, fileId: "sql1", title: "Reshape", kind: "transform", completed: 1, total: 10, note: "" };
  await render();
  expect(host.textContent).not.toContain("synthetic-copy.sql");
  expect(control<HTMLButtonElement>("Close data tools").disabled).toBe(true);
  await click("Cancel Reshape");
  expect(control<HTMLButtonElement>("Cancel Reshape").textContent).toBe("Cancelling…");
  expect(control<HTMLButtonElement>("Close data tools").disabled).toBe(false);
  await act(async () => { store.bigFileJob = null; operation.reject(new Error("operation cancelled")); });
  await render();
  expect(api.CancelJob).toHaveBeenCalledWith("job1");
  expect(host.querySelector('[role="alert"]')?.textContent).toBe("operation cancelled");
  expect(host.querySelectorAll(".bigtools__ok")).toHaveLength(0);
  expect(host.textContent).not.toContain("Cancelling");
  expect(control<HTMLButtonElement>("Close data tools").disabled).toBe(false);
});
