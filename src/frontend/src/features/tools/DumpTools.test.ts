// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useStore, type ToolResult } from "../../state/store";
import CleanDumpModal from "./CleanDumpModal";
import ToolsModal from "./ToolsModal";

const mocks = vi.hoisted(() => ({
  extract: vi.fn(), csv: vi.fn(), split: vi.fn(), clean: vi.fn(),
  staged: vi.fn(), preview: vi.fn(), convert: vi.fn(), project: vi.fn(),
}));
vi.mock("../../api/services", () => ({
  Workspace: {
    ExtractDumpTable: mocks.extract,
    DumpTableToCsv: mocks.csv,
    SplitDump: mocks.split,
    TransformDump: mocks.clean,
    PreviewCsvToSql: mocks.preview,
    ConvertCsvToSql: mocks.convert,
    ProjectCsv: mocks.project,
  },
  Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {},
  BigFile: { GetStagingState: mocks.staged }, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => error instanceof Error ? error.message : String(error),
}));

const rel = "data/ dump.sql";
const table = "../users";
const dump: ToolResult = {
  kind: "dump",
  title: "SQL dump analysis",
  rel,
  dump: {
    tables: [{ name: table, createOffset: 0, insertOffset: 10 }],
    createTables: 1,
    insertTables: 1,
    copyBlocks: 1,
    mysqldump: false,
    truncated: false,
  },
};

let host: HTMLDivElement;
let root: Root;
const refreshTree = vi.fn(async () => {});

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.resetAllMocks();
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceInstanceId: 1, root: "/workspace", refreshTree }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function clickButton(label: string) {
  const button = Array.from(host.querySelectorAll("button")).find((item) => item.textContent?.trim() === label);
  expect(button).toBeDefined();
  return act(async () => button!.click());
}

function updateOutput(value: string) {
  const input = host.querySelector<HTMLInputElement>("form input")!;
  const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  return act(async () => {
    setValue.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

describe("small SQL dump outputs", () => {
  it("invalidates a table selection when a clean editor reloads a different revision", async () => {
    const file = {
      instanceId: 1, path: rel, kind: "file" as const, name: rel, content: "", savedContent: "",
      language: "sql", revision: "v1", tooLarge: false, binary: false,
    };
    useStore.setState({ toolResult: dump, tabs: [file] });
    await act(async () => root.render(createElement(ToolsModal)));
    await clickButton(".csv");
    await act(async () => useStore.setState({ tabs: [{ ...file, revision: "v2" }] }));
    expect(host.querySelector("form")).toBeNull();
    expect(host.querySelector("[role='alert']")?.textContent).toContain("source changed");
  });

  it("disables CSV when only schema was discovered", async () => {
    useStore.setState({ toolResult: { ...dump, dump: { ...dump.dump, tables: [{ name: table, createOffset: 0, insertOffset: -1 }] } } });
    await act(async () => root.render(createElement(ToolsModal)));
    await clickButton(".csv");
    expect(host.querySelector("form")).toBeNull();
  });

  it("does not export a staged revision or a stale source from disk", async () => {
    const tab = {
      instanceId: 1, path: rel, kind: "file" as const, name: rel, content: "", savedContent: "",
      language: "sql", revision: "v1", tooLarge: true, binary: false, largeFileSessionId: "session",
    };
    mocks.staged.mockResolvedValue({ editCount: 1, savedCopy: true });
    useStore.setState({ tabs: [tab], activePath: rel });
    const output = { kind: "csv" as const, table, rel, outRel: "users.csv" };
    expect(await useStore.getState().writeDumpOutput(output)).toMatchObject({ kind: "error", message: expect.stringContaining("saved copy") });
    useStore.setState({ tabs: [{ ...tab, staleOnDisk: true }] });
    expect(await useStore.getState().writeDumpOutput(output)).toMatchObject({ kind: "error", message: expect.stringContaining("changed on disk") });
    expect(mocks.csv).not.toHaveBeenCalled();
  });

  it("checks for unsaved editor content even when the grid is active", async () => {
    const file = {
      instanceId: 1, path: "data.csv", kind: "file" as const, name: "data.csv", content: "changed", savedContent: "",
      language: "csv", revision: "v1", tooLarge: false, binary: false,
    };
    const grid = { ...file, instanceId: 2, path: "table:data.csv", kind: "table" as const, rel: file.path };
    useStore.setState({ tabs: [file, grid], activePath: grid.path });
    useStore.getState().openDataTools();
    await useStore.getState().runCsvToSql();
    expect(mocks.preview).not.toHaveBeenCalled();
    expect(useStore.getState().dataTools).toBeNull();
    expect(useStore.getState().toolResult).toMatchObject({ kind: "error", message: expect.stringContaining("Save your edits") });
  });

  it("keeps CSV export errors inside the dialog and lets the user retry a different destination", async () => {
    useStore.setState({ toolResult: { kind: "schema", title: "Schema", rel: "data/users.tsv", schema: {
      rowsScanned: 1, truncated: false,
      columns: [{ name: "id", type: "BIGINT", nonNull: 1, null: 0, samples: ["1"] }],
    } } });
    mocks.project.mockRejectedValueOnce(new Error("Destination exists")).mockResolvedValueOnce(1);
    await act(async () => root.render(createElement(ToolsModal)));
    await clickButton("Export 1 column →");
    expect(host.textContent).toContain("users-cols.tsv");
    await clickButton("Save selected columns");
    expect(host.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain("Destination exists");
    await updateOutput("data/other.tsv");
    await clickButton("Save selected columns");
    expect(mocks.project).toHaveBeenLastCalledWith("data/users.tsv", "data/other.tsv", ["id"]);
    expect(useStore.getState().toolResult).toBeNull();
  });

  it("requires a fresh preview after editing the SQL table and keeps output whitespace", async () => {
    useStore.setState({ toolResult: { kind: "sql", title: "SQL", rel: "a.csv", table: "a", out: "a.sql", sql: "old" } });
    mocks.preview.mockResolvedValue("new SQL");
    mocks.convert.mockResolvedValue({ rows: 1 });
    await act(async () => root.render(createElement(ToolsModal)));
    const [name, path] = host.querySelectorAll("input");
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    await act(async () => {
      setValue.call(name, "new_name");
      name.dispatchEvent(new Event("input", { bubbles: true }));
      setValue.call(path, " output.sql ");
      path.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await clickButton("Save .sql");
    expect(mocks.convert).not.toHaveBeenCalled();
    await clickButton("Update preview");
    expect(host.querySelector("pre")?.textContent).toBe("new SQL");
    await clickButton("Save .sql");
    expect(mocks.convert).toHaveBeenCalledWith("a.csv", " output.sql ", "new_name", true);
  });
  it("reviews a generated SQL destination, keeps a collision visible, and retries with the exact path", async () => {
    useStore.setState({ toolResult: dump });
    mocks.extract.mockRejectedValueOnce(new Error("output already exists")).mockResolvedValueOnce({ bytes: 18 });
    await act(async () => root.render(createElement(ToolsModal)));

    await clickButton(".sql");
    expect(mocks.extract).not.toHaveBeenCalled();
    expect(host.querySelector("form input")).toHaveProperty("value", "data/.._users.sql");
    expect(host.textContent).toContain("/workspace/data/ dump.sql");
    expect(host.textContent).toContain("/workspace/data/.._users.sql");
    await clickButton(`Extract ${table} as SQL`);
    expect(mocks.extract).toHaveBeenCalledWith(rel, table, "data/.._users.sql");
    expect(host.querySelector("[role='alert']")?.textContent).toContain("output already exists");

    const destination = " exports/ users.sql ";
    await updateOutput(destination);
    await clickButton(`Extract ${table} as SQL`);
    expect(mocks.extract).toHaveBeenLastCalledWith(rel, table, destination);
    expect(host.querySelector("[role='status']")?.textContent).toBe(`Wrote /workspace/${destination} (18 bytes).`);
    expect(host.querySelector("[role='dialog']")).not.toBeNull();
    expect(host.querySelector("[role='alert']")).toBeNull();
  });

  it("shows an editable CSV destination before exporting table data", async () => {
    useStore.setState({ toolResult: dump });
    mocks.csv.mockResolvedValue(1);
    await act(async () => root.render(createElement(ToolsModal)));

    await clickButton(".csv");
    expect(mocks.csv).not.toHaveBeenCalled();
    expect(host.querySelector("form input")).toHaveProperty("value", "data/.._users.csv");
    await clickButton(`Extract ${table} as CSV`);
    expect(mocks.csv).toHaveBeenCalledWith(rel, table, "data/.._users.csv");
    expect(host.querySelector("[role='status']")?.textContent).toContain("/workspace/data/.._users.csv");
  });

  it("refreshes the tree and reports possible partial output after a split error", async () => {
    useStore.setState({ toolResult: dump });
    mocks.split.mockRejectedValue(new Error("users.sql already exists"));
    await act(async () => root.render(createElement(ToolsModal)));

    await clickButton("Split all to files");
    expect(mocks.split).not.toHaveBeenCalled();
    expect(host.querySelector("form input")).toHaveProperty("value", "data/ dump-tables");
    await clickButton("Split dump");
    expect(mocks.split).toHaveBeenCalledWith(rel, "data/ dump-tables");
    expect(host.querySelector("[role='alert']")?.textContent).toContain("Files written before the error");
    expect(refreshTree).toHaveBeenCalledOnce();
  });

  it("preserves whitespace in the clean dump's edited output and leaves the receipt visible", async () => {
    useStore.setState({ cleanDump: { rel } });
    mocks.clean.mockResolvedValue({ replacements: 2 });
    await act(async () => root.render(createElement(CleanDumpModal)));

    expect(host.querySelector("form input")).toHaveProperty("value", "data/ dump-clean.sql");
    const destination = " exports/ clean.sql ";
    await updateOutput(destination);
    await clickButton("Clean dump");
    expect(mocks.clean).toHaveBeenCalledWith(rel, destination, expect.objectContaining({ removeDefiner: true }));
    expect(host.querySelector("[role='status']")?.textContent).toBe(`Wrote /workspace/${destination} (2 replacements).`);
  });
});
