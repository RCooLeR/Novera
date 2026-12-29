import type { StateCreator } from "zustand";
import { BigFile, Workspace, errMessage, type DumpTransform } from "../../api/services";
import { displayPath } from "../../lib/workspace/displayPath";
import { activeResourceCapabilities, resourceCommandEligibility } from "../../lib/workspace/resourceCapabilities";
import {
  reconcileBigFileJob,
  type BigFileJobState,
  type BigFileJobEventType,
} from "../../lib/bigfile/bigFileJobState";
import type { ToolResult, State } from "../storeTypes";
import { toolOperation } from "../operations";
import { canReportWorkspaceDiagnostic, dirOf, isUnsavedResourceTab, tabResourcePath } from "../reconcile";

type DumpOutput = { rel: string; outRel: string } & (
  | { kind: "sql" | "csv"; table: string }
  | { kind: "split" }
  | { kind: "clean"; transform: DumpTransform }
);

export type DumpOutputFeedback = { kind: "success" | "error"; message: string };

const DUMP_OUTPUT_LABELS: Record<DumpOutput["kind"], string> = {
  sql: "SQL table extraction",
  csv: "SQL table to CSV export",
  split: "SQL dump split",
  clean: "SQL dump cleanup",
};

// A grid tab and an editor can refer to the same file. Check both, including
// staged revisions saved as a separate copy, before reading the disk source.
export function dataToolSourceProblem(state: State, rel: string): string {
  if (state.workspaceTransitioning) return "Wait for the folder change to finish.";
  for (const tab of state.tabs) {
    if (tabResourcePath(tab) !== rel) continue;
    if (tab.staleOnDisk) return "The source changed on disk. Reload it before using data tools.";
    if (isUnsavedResourceTab(tab)) return "Data tools read the file on disk. Save your edits or open the saved copy first.";
  }
  return "";
}

export async function checkDataToolSession(sessionId: string) {
  const staging = await BigFile.GetStagingState(sessionId);
  if (staging.editCount > 0) {
    throw new Error("The staged version differs from the original. Open the saved copy to use data tools on your edits.");
  }
}

export function dataToolSource(get: () => State, rel: string) {
  const { workspaceInstanceId, tabs } = get();
  const sources = tabs.filter((tab) => tab.kind !== "diff" && tabResourcePath(tab) === rel);
  const current = () => get().workspaceInstanceId === workspaceInstanceId && !get().workspaceTransitioning;
  const unchanged = () => sources.every((source) => get().tabs.some((tab) =>
    tab.instanceId === source.instanceId && tabResourcePath(tab) === rel &&
    tab.revision === source.revision && tab.sourceVersion === source.sourceVersion &&
    tab.largeFileSessionId === source.largeFileSessionId
  ));
  return {
    current,
    unchanged,
    async check() {
      const issue = dataToolSourceProblem(get(), rel);
      if (issue) throw new Error(issue);
      for (const tab of sources) {
        if (tab.largeFileSessionId) await checkDataToolSession(tab.largeFileSessionId);
      }
      if (!current()) throw new Error("The folder changed.");
      const problem = dataToolSourceProblem(get(), rel);
      if (problem) throw new Error(problem);
      if (!unchanged()) throw new Error("The source changed. Reopen data tools.");
    },
  };
}

export interface ToolsSlice extends BigFileJobState {
  // Tools menu (CSV/dump utilities) result shown in a modal
  toolResult: ToolResult | null;
  toolBusy: boolean;
  cleanDump: { rel: string } | null; // active "Clean SQL dump" form target
  dataTools: { rel: string } | null; // active "Data tools" (big-file CSV/SQL toolset) target
  runCsvSchema: () => Promise<void>;
  runDumpAnalyze: () => Promise<void>;
  runCsvToSql: () => Promise<void>;
  saveCsvToSql: (rel: string, outRel: string, table: string) => Promise<void>;
  writeDumpOutput: (output: DumpOutput) => Promise<DumpOutputFeedback | null>;
  exportCsvColumns: (rel: string, columns: string[]) => Promise<void>;
  addCsvColumn: (rel: string, name: string, value: string) => Promise<void>;
  openCleanDump: () => void;
  openDataTools: () => void;
  closeDataTools: () => void;
  applyBigFileJobEvent: (type: BigFileJobEventType, payload: Record<string, unknown>) => void;
  cancelCleanDump: () => void;
  closeToolResult: () => void;
}

export const createToolsSlice: StateCreator<State, [], [], ToolsSlice> = (set, get) => ({
  toolResult: null,
  toolBusy: false,
  cleanDump: null,
  dataTools: null,
  bigFileJob: null,
  bigFileJobSequence: 0,

  runCsvSchema: async () => {
    const { csv, path } = activeResourceCapabilities(get().tabs, get().activePath);
    if (!csv || !path) {
      get().setStatus("Open a CSV or TSV file first to infer its schema.", "error");
      return;
    }
    const name = path.split("/").pop() ?? path;
    const operation = toolOperation.tryAcquire("CSV schema");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, path);
    set({ toolBusy: true, toolResult: null });
    try {
      await source.check();
      const schema = await Workspace.InferTableSchema(path, "");
      if (!source.current()) return;
      if (!source.unchanged()) throw new Error("Source changed during schema detection. Retry the analysis.");
      set({ toolResult: { kind: "schema", title: `Schema · ${name}`, rel: path, schema } });
    } catch (e) {
      if (!source.current()) return;
      set({ toolResult: { kind: "error", title: `Schema · ${name}`, message: errMessage(e) } });
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  runDumpAnalyze: async () => {
    const { dump, path } = activeResourceCapabilities(get().tabs, get().activePath);
    if (!dump || !path) {
      get().setStatus("Open a .sql or .dump file first to analyze it.", "error");
      return;
    }
    const name = path.split("/").pop() ?? path;
    const operation = toolOperation.tryAcquire("SQL dump analysis");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, path);
    set({ toolBusy: true, toolResult: null });
    try {
      await source.check();
      const dump = await Workspace.AnalyzeSQLDump(path);
      if (!source.current()) return;
      if (!source.unchanged()) throw new Error("Source changed while reading the dump. Retry the analysis.");
      set({ toolResult: { kind: "dump", title: `SQL dump · ${name}`, rel: path, dump } });
    } catch (e) {
      if (!source.current()) return;
      set({ toolResult: { kind: "error", title: `SQL dump · ${name}`, message: errMessage(e) } });
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  runCsvToSql: async () => {
    const { csv, path } = activeResourceCapabilities(get().tabs, get().activePath);
    if (!csv || !path) {
      get().setStatus("Open a CSV or TSV file first to convert it to SQL.", "error");
      return;
    }
    const name = path.split("/").pop() ?? path;
    const table = name.replace(/\.[^.]+$/, "");
    const dir = dirOf(path);
    const out = dir ? `${dir}/${table}.sql` : `${table}.sql`;
    const operation = toolOperation.tryAcquire("CSV to SQL preview");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, path);
    set({ toolBusy: true, toolResult: null });
    try {
      await source.check();
      const sql = await Workspace.PreviewCsvToSql(path, table, true);
      if (!source.current()) return;
      if (!source.unchanged()) throw new Error("Source changed during SQL preview. Retry the preview.");
      if (!sql) throw new Error("There are no CSV rows to convert.");
      set({ toolResult: { kind: "sql", title: `CSV → SQL · ${name}`, rel: path, table, out, sql } });
    } catch (e) {
      if (!source.current()) return;
      set({ toolResult: { kind: "error", title: `CSV → SQL · ${name}`, message: errMessage(e) } });
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  saveCsvToSql: async (rel, outRel, table) => {
    const operation = toolOperation.tryAcquire("CSV to SQL export");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, rel);
    set({ toolBusy: true });
    try {
      await source.check();
      const sum = await Workspace.ConvertCsvToSql(rel, outRel, table || "data", true);
      if (!source.current()) return;
      set({ toolResult: null });
      get().setStatus(`Wrote ${outRel} (${sum.rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
      if (!source.current()) return;
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  writeDumpOutput: async (output) => {
    const { rel, outRel, kind } = output;
    const { root, workspaceInstanceId } = get();
    const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
    if (!isCurrent()) return null;
    if (!outRel.trim()) return { kind: "error", message: "Enter an output path." };

    const operation = toolOperation.tryAcquire(DUMP_OUTPUT_LABELS[kind]);
    if (!operation) {
      return { kind: "error", message: `Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.` };
    }

    const destination = displayPath(root, outRel);
    const source = dataToolSource(get, rel);
    set({ toolBusy: true });
    try {
      await source.check();
      let message: string;
      switch (kind) {
        case "sql": {
          const result = await Workspace.ExtractDumpTable(rel, output.table, outRel);
          message = `Wrote ${destination} (${result.bytes.toLocaleString()} bytes).`;
          break;
        }
        case "csv": {
          const rows = await Workspace.DumpTableToCsv(rel, output.table, outRel);
          message = `Wrote ${destination} (${rows.toLocaleString()} rows).`;
          break;
        }
        case "split": {
          const result = await Workspace.SplitDump(rel, outRel);
          message = `Wrote ${result.tables.toLocaleString()} ${result.tables === 1 ? "file" : "files"} under ${destination}.`;
          break;
        }
        case "clean": {
          const result = await Workspace.TransformDump(rel, outRel, output.transform);
          message = `Wrote ${destination} (${result.replacements.toLocaleString()} replacements).`;
          break;
        }
      }
      if (!isCurrent()) return null;
      get().setStatus(message, "success");
      void get().refreshTree();
      return { kind: "success", message };
    } catch (e) {
      if (!isCurrent()) return null;
      let message = `${DUMP_OUTPUT_LABELS[kind]} failed for ${destination}. ${errMessage(e)}`;
      if (kind === "split") {
        // The backend commits one file at a time. The bridge returns only
        // the error if a later table fails, so refresh any published files.
        message += " Files written before the error may be in the output folder.";
        void get().refreshTree();
      }
      get().setStatus(message, "error");
      return { kind: "error", message };
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  addCsvColumn: async (rel, name, value) => {
    if (!name.trim()) {
      get().setStatus("Enter a column name.", "error");
      return;
    }
    const base = (rel.split("/").pop() ?? rel).replace(/\.[^.]+$/, "");
    const dir = dirOf(rel);
    const ext = /\.tsv$/i.test(rel) ? "tsv" : "csv";
    const out = (dir ? dir + "/" : "") + base + "-plus." + ext;
    const operation = toolOperation.tryAcquire("CSV column export");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, rel);
    set({ toolBusy: true });
    try {
      await source.check();
      const rows = await Workspace.AddCsvColumn(rel, out, name.trim(), value);
      if (!source.current()) return;
      set({ toolResult: null });
      get().setStatus(`Wrote ${out} (added "${name.trim()}", ${rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
      if (!source.current()) return;
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  exportCsvColumns: async (rel, columns) => {
    if (columns.length === 0) {
      get().setStatus("Select at least one column to export.", "error");
      return;
    }
    const name = (rel.split("/").pop() ?? rel).replace(/\.[^.]+$/, "");
    const dir = dirOf(rel);
    const ext = /\.tsv$/i.test(rel) ? "tsv" : "csv";
    const out = (dir ? dir + "/" : "") + name + "-cols." + ext;
    const operation = toolOperation.tryAcquire("CSV column projection");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    const source = dataToolSource(get, rel);
    set({ toolBusy: true });
    try {
      await source.check();
      const rows = await Workspace.ProjectCsv(rel, out, columns);
      if (!source.current()) return;
      set({ toolResult: null });
      get().setStatus(`Wrote ${out} (${columns.length} cols, ${rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
      if (!source.current()) return;
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  openCleanDump: () => {
    const { dump, path } = activeResourceCapabilities(get().tabs, get().activePath);
    if (!dump || !path) {
      get().setStatus("Open a .sql or .dump file first to clean it.", "error");
      return;
    }
    const issue = dataToolSourceProblem(get(), path);
    if (issue) {
      get().setStatus(issue, "error");
      return;
    }
    set({ cleanDump: { rel: path } });
  },

  cancelCleanDump: () => set({ cleanDump: null }),

  openDataTools: () => {
    const resource = activeResourceCapabilities(get().tabs, get().activePath);
    const { path } = resource;
    if (!path || !resourceCommandEligibility(resource, false).dataTools) {
      get().setStatus("Open a .csv, .tsv, .sql, .dump, .txt, or .text file to use data tools.", "error");
      return;
    }
    const issue = dataToolSourceProblem(get(), path);
    if (issue) {
      get().setStatus(issue, "error");
      return;
    }
    set({ dataTools: { rel: path } });
  },

  closeDataTools: () => set({ dataTools: null }),

  applyBigFileJobEvent: (type, payload) => {
    set((state) => reconcileBigFileJob(state, type, payload));
  },

  closeToolResult: () => set({ toolResult: null }),
});
