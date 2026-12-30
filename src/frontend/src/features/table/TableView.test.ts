// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { query, tableInfo, setStatus, close, save, openTableInViewer } = vi.hoisted(() => ({
  query: vi.fn(), tableInfo: vi.fn(), setStatus: vi.fn(), close: vi.fn(), save: vi.fn(), openTableInViewer: vi.fn(),
}));
vi.mock("../../api/services", () => ({
  Workspace: { QueryTable: query, TableInfo: tableInfo, CloseTable: close },
  Shell: { SaveTextFile: save }, errMessage: (error: unknown) => String(error),
}));
vi.mock("../../state/store", () => ({
  useStore: (select: (state: { setStatus: typeof setStatus; openTableInViewer: typeof openTableInViewer }) => unknown) =>
    select({ setStatus, openTableInViewer }),
}));
vi.mock("../../components/VirtualGrid", () => ({
  default: ({ rows, onVisibleRange }: { rows: string[][]; onVisibleRange: (start: number, end: number) => void }) =>
    createElement("button", { onClick: () => onVisibleRange(4000, 4020) }, rows.flat().join(",")),
}));
import TableView from "./TableView";

let host: HTMLDivElement;
let root: Root;
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((yes) => { resolve = yes; });
  return { promise, resolve };
}
function page(value: string) {
  return { columns: ["value"], rows: [[value]], sheet: "", delimiter: ",", capped: false, message: "", hasMore: true, totalRows: 10_000 };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  query.mockReset();
  close.mockReset().mockResolvedValue(undefined);
  save.mockReset().mockResolvedValue("");
  tableInfo.mockResolvedValue({ rows: 10_000 });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
function render(sourceVersion = 0) {
  return act(async () => root.render(createElement(TableView, { rel: "data.csv", sourceVersion })));
}
function requestDistantWindow() {
  return act(async () => host.querySelector(".dbq__results button")!.dispatchEvent(new MouseEvent("click", { bubbles: true })));
}

describe("TableView query ownership", () => {
  it("cancels both unfinished scans when the source changes", async () => {
    const pageCancel = vi.fn();
    const countCancel = vi.fn();
    query.mockReturnValueOnce(Object.assign(deferred().promise, { cancel: pageCancel }))
      .mockResolvedValueOnce(page("replacement"));
    tableInfo.mockReturnValueOnce(Object.assign(deferred().promise, { cancel: countCancel }));
    await render();
    await render(1);
    expect(pageCancel).toHaveBeenCalledOnce();
    expect(countCancel).toHaveBeenCalledOnce();
    expect(host.textContent).toContain("replacement");
  });

  it("offers a bounded text view after the grid rejects a malformed record", async () => {
    const error = new Error("CSV record exceeds the logical-record limit");
    query.mockRejectedValueOnce(error);
    tableInfo.mockRejectedValueOnce(error);
    await render();
    expect(host.textContent?.split(error.message)).toHaveLength(2);
    expect(host.textContent).toContain("Total unavailable");
    const viewer = Array.from(host.querySelectorAll("button")).find((button) => button.textContent === "Open in large-file viewer");
    expect(viewer).toBeDefined();
    await act(async () => viewer?.click());
    expect(openTableInViewer).toHaveBeenCalledWith("data.csv");
    expect(host.textContent).toContain("Retry");
  });

  it("releases settled and late page leases without closing a replacement", async () => {
    const pending = deferred<ReturnType<typeof page> & { readerId: string }>();
    query.mockResolvedValueOnce({ ...page("current"), readerId: "1" })
      .mockReturnValueOnce(pending.promise).mockResolvedValueOnce({ ...page("new"), readerId: "3" });
    await render();
    await requestDistantWindow();
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    await render(1);
    expect(close).toHaveBeenCalledWith("data.csv", "1");
    await act(async () => { pending.resolve({ ...page("old"), readerId: "2" }); await pending.promise; });
    expect(close).toHaveBeenCalledWith("data.csv", "2");
    expect(close).not.toHaveBeenCalledWith("data.csv", "3");
  });

  it("advances by the actual byte-limited page size and exports only that window", async () => {
    query.mockResolvedValueOnce(page("first")).mockResolvedValueOnce({ ...page("second"), columnsTruncated: true });
    await render();
    const button = (name: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === name)!;
    await act(async () => button("Next").click());
    expect(query.mock.calls[1][1].offset).toBe(1);
    expect(host.textContent).toContain("Extra fields omitted");
    expect(host.textContent).toContain("rows 2–2");
    await act(async () => button("Export window").click());
    expect(save).toHaveBeenCalledWith("data-rows-2-2.csv", "value\nsecond");
    await act(async () => {
      query.mockResolvedValueOnce(page("first"));
      button("Previous").click();
    });
    expect(query.mock.calls[2][1].offset).toBe(0);
  });

  it("reports apostrophes added to spreadsheet exports", async () => {
    query.mockResolvedValueOnce(page("@handle"));
    save.mockResolvedValueOnce("export.csv");
    await render();
    const button = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === "Export window")!;
    await act(async () => button.click());
    expect(save).toHaveBeenCalledWith("data-rows-1-1.csv", "value\n'@handle");
    expect(setStatus).toHaveBeenCalledWith(expect.stringContaining("apostrophe to 1 cell "), "success");
  });

  it("keeps filter and delimiter controls usable on failure", async () => {
    query.mockRejectedValueOnce(new Error("Row too large")).mockResolvedValueOnce(page("recovered"));
    await render();
    expect(host.querySelector("[role=alert]")!.textContent).toContain("Row too large");
    expect(host.querySelector(".dbq__filter")).not.toBeNull();
    expect(host.querySelector("select")).not.toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>(".dbq__error button")!.click());
    expect(host.textContent).toContain("recovered");
  });
  it("cancels a debounced scroll request when the source version changes", async () => {
    query.mockResolvedValue(page("old"));
    await render();
    await requestDistantWindow();
    query.mockResolvedValue(page("new"));
    await render(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(query.mock.calls.map(([, options]) => options.offset)).toEqual([0, 4000]);
    expect(host.querySelector(".dbq__results")!.textContent).toBe("new");
  });

  it("ignores an in-flight page from the replaced source", async () => {
    const obsolete = deferred<ReturnType<typeof page>>();
    query.mockResolvedValueOnce(page("initial")).mockReturnValueOnce(obsolete.promise).mockResolvedValueOnce(page("new"));
    await render();
    await requestDistantWindow();
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    await render(1);
    await act(async () => { obsolete.resolve(page("obsolete")); await obsolete.promise; });
    expect(host.querySelector(".dbq__results")!.textContent).toBe("new");
    expect(setStatus).not.toHaveBeenCalled();
  });
});

it("keeps the same-query window and mounted grid across a source refresh", async () => {
  const window = { ...page("rows"), rows: Array.from({ length: 800 }, () => ["rows"]) };
  query.mockResolvedValue(window);
  await render();
  await requestDistantWindow();
  await act(async () => { await vi.advanceTimersByTimeAsync(90); });
  expect(query.mock.lastCall?.[1].offset).toBe(3800);
  const grid = host.querySelector(".dbq__results button");
  await render(1);
  expect(query.mock.lastCall?.[1].offset).toBe(3800);
  expect(host.querySelector(".dbq__results button")).toBe(grid);
});

it("clamps the renewed window when the source shrinks below the previous offset", async () => {
  const window = { ...page("rows"), rows: Array.from({ length: 800 }, () => ["rows"]) };
  query.mockResolvedValue(window);
  await render(); await requestDistantWindow();
  await act(async () => { await vi.advanceTimersByTimeAsync(90); });
  query.mockResolvedValueOnce({ ...page(""), rows: [], totalRows: 100, hasMore: false })
    .mockResolvedValueOnce({ ...page("remaining"), totalRows: 100, hasMore: false });
  await render(1);
  expect(query.mock.lastCall?.[1].offset).toBe(0);
  expect(host.textContent).toContain("remaining");
});
