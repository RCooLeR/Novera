// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { BigFile } from "../../../api/services";
import CsvTools from "./CsvTools";

vi.mock("../../../api/services", () => ({ BigFile: { CsvRedactViaDialog: vi.fn(), CsvSampleViaDialog: vi.fn() } }));

it("allows typing 10 without rewriting the first digit and rejects fractions", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(CsvTools, {
      fileId: "csv", columns: ["id"], sourceGeneration: 7, delim: ",", hasHeader: true,
      unavailable: false, runInspection: vi.fn(), run: async (_, execute) => { await execute(); },
    })));
    const input = host.querySelector<HTMLInputElement>('[aria-label="Sample every Nth row"]')!;
    const button = host.querySelector<HTMLButtonElement>('[aria-label="Run CSV sampling"]')!;
    const change = (value: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    for (const value of ["", "1", "2.5"]) {
      await change(value);
      expect(input.value).toBe(value);
      expect(button.disabled).toBe(true);
    }
    await change("10");
    await act(async () => button.click());
    expect(BigFile.CsvSampleViaDialog).toHaveBeenCalledWith("csv", 7, ",", true, 10);
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("masks row one until the detected header is explicitly confirmed", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(CsvTools, {
      fileId: "csv", columns: ["address"], sourceGeneration: 7, delim: ",", hasHeader: true,
      unavailable: false, runInspection: vi.fn(), run: async (_, execute) => { await execute(); },
    })));
    const button = host.querySelector<HTMLButtonElement>('[aria-label="Run CSV redaction"]')!;
    const group = button.closest(".bigtools__tool")!;
    const [header, column] = group.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
    expect(header.checked).toBe(false);
    expect(button.disabled).toBe(true);
    await act(async () => column.click());
    await act(async () => button.click());
    expect(vi.mocked(BigFile.CsvRedactViaDialog).mock.calls[0].slice(0, 4)).toEqual(["csv", 7, ",", false]);
    await act(async () => header.click());
    await act(async () => button.click());
    expect(vi.mocked(BigFile.CsvRedactViaDialog).mock.calls[1][3]).toBe(true);
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("keeps profile available on legacy encodings and asks before filtering row one", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const host = document.createElement("div");
  const root = createRoot(host);
  const show = (readOnly: boolean) => act(async () => root.render(createElement(CsvTools, {
    fileId: "csv", columns: ["id"], sourceGeneration: 7, delim: ",", hasHeader: false,
    readOnly, unavailable: false, runInspection: vi.fn(), run: vi.fn(),
  })));
  try {
    await show(true);
    const buttons = Array.from(host.querySelectorAll("button"));
    expect(buttons.find((button) => button.textContent === "Profile")?.disabled).toBe(false);
    expect(buttons.find((button) => button.textContent === "JSONL")?.disabled).toBe(true);
    await show(false);
    const filter = host.querySelector<HTMLButtonElement>('[aria-label="Run CSV row filter"]')!;
    expect(filter.disabled).toBe(true);
    await act(async () => filter.closest(".bigtools__tool")!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click());
    expect(filter.disabled).toBe(false);
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});
