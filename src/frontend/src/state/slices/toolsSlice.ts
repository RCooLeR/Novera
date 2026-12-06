import type { StateCreator } from "zustand";
import { Workspace, errMessage, type DumpTransform } from "../../api/services";
import { activeResourceCapabilities } from "../../lib/workspace/resourceCapabilities";
import {
  reduceBigFileJobEvent,
  type ActiveBigFileJob,
  type BigFileJobEventType,
} from "../../lib/bigfile/bigFileJobState";
import type { ToolResult, State } from "../storeTypes";
import { toolOperation } from "../operations";
import { dirOf } from "../reconcile";

export interface ToolsSlice {
  // Tools menu (CSV/dump utilities) result shown in a modal
  toolResult: ToolResult | null;
  toolBusy: boolean;
  cleanDump: { rel: string } | null; // active "Clean SQL dump" form target
  dataTools: { rel: string } | null; // active "Data tools" (big-file CSV/SQL toolset) target
  bigFileJob: ActiveBigFileJob | null;
  runCsvSchema: () => Promise<void>;
  runDumpAnalyze: () => Promise<void>;
  runCsvToSql: () => Promise<void>;
  saveCsvToSql: (rel: string, outRel: string, table: string) => Promise<void>;
  extractDumpTable: (rel: string, table: string) => Promise<void>;
  dumpTableToCsv: (rel: string, table: string) => Promise<void>;
  splitDump: (rel: string) => Promise<void>;
  exportCsvColumns: (rel: string, columns: string[]) => Promise<void>;
  addCsvColumn: (rel: string, name: string, value: string) => Promise<void>;
  openCleanDump: () => void;
  openDataTools: () => void;
  closeDataTools: () => void;
  applyBigFileJobEvent: (type: BigFileJobEventType, payload: Record<string, unknown>) => void;
  applyCleanDump: (rel: string, outRel: string, t: DumpTransform) => Promise<void>;
  cancelCleanDump: () => void;
  closeToolResult: () => void;
}

export const createToolsSlice: StateCreator<State, [], [], ToolsSlice> = (set, get) => ({
  toolResult: null,
  toolBusy: false,
  cleanDump: null,
  dataTools: null,
  bigFileJob: null,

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
    set({ toolBusy: true, toolResult: null });
    try {
      const schema = await Workspace.InferTableSchema(path, "");
      set({ toolResult: { kind: "schema", title: `Schema · ${name}`, rel: path, schema } });
    } catch (e) {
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
    set({ toolBusy: true, toolResult: null });
    try {
      const dump = await Workspace.AnalyzeSQLDump(path);
      set({ toolResult: { kind: "dump", title: `SQL dump · ${name}`, rel: path, dump } });
    } catch (e) {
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
    set({ toolBusy: true, toolResult: null });
    try {
      const sql = await Workspace.PreviewCsvToSql(path, table, true);
      set({ toolResult: { kind: "sql", title: `CSV → SQL · ${name}`, rel: path, table, out, sql } });
    } catch (e) {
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
    set({ toolBusy: true });
    try {
      const sum = await Workspace.ConvertCsvToSql(rel, outRel, table || "data", true);
      set({ toolResult: null });
      get().setStatus(`Wrote ${outRel} (${sum.rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  extractDumpTable: async (rel, table) => {
    const dir = dirOf(rel);
    const out = dir ? `${dir}/${table}.sql` : `${table}.sql`;
    const operation = toolOperation.tryAcquire("SQL table extraction");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const res = await Workspace.ExtractDumpTable(rel, table, out);
      set({ toolResult: null });
      get().setStatus(`Extracted ${table} → ${out} (${res.bytes.toLocaleString()} bytes)`, "success");
      void get().refreshTree();
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  splitDump: async (rel) => {
    const name = (rel.split("/").pop() ?? rel).replace(/\.[^.]+$/, "");
    const dir = dirOf(rel);
    const outDir = dir ? `${dir}/${name}-tables` : `${name}-tables`;
    const operation = toolOperation.tryAcquire("SQL dump split");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const res = await Workspace.SplitDump(rel, outDir);
      set({ toolResult: null });
      get().setStatus(`Split into ${res.tables} files under ${outDir}`, "success");
      void get().refreshTree();
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  dumpTableToCsv: async (rel, table) => {
    const dir = dirOf(rel);
    const out = dir ? `${dir}/${table}.csv` : `${table}.csv`;
    const operation = toolOperation.tryAcquire("SQL table to CSV export");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const rows = await Workspace.DumpTableToCsv(rel, table, out);
      set({ toolResult: null });
      get().setStatus(`Extracted ${table} → ${out} (${rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
      get().setStatus(errMessage(e), "error");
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
    const out = dir ? `${dir}/${base}-plus.csv` : `${base}-plus.csv`;
    const operation = toolOperation.tryAcquire("CSV column export");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const rows = await Workspace.AddCsvColumn(rel, out, name.trim(), value);
      set({ toolResult: null });
      get().setStatus(`Wrote ${out} (added "${name.trim()}", ${rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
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
    const out = dir ? `${dir}/${name}-cols.csv` : `${name}-cols.csv`;
    const operation = toolOperation.tryAcquire("CSV column projection");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const rows = await Workspace.ProjectCsv(rel, out, columns);
      set({ toolResult: null });
      get().setStatus(`Wrote ${out} (${columns.length} cols, ${rows.toLocaleString()} rows)`, "success");
      void get().refreshTree();
    } catch (e) {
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
    set({ cleanDump: { rel: path } });
  },

  cancelCleanDump: () => set({ cleanDump: null }),

  openDataTools: () => {
    const { csv, dump, path } = activeResourceCapabilities(get().tabs, get().activePath);
    if ((!csv && !dump) || !path) {
      get().setStatus("Open a .csv, .tsv, .sql, or .dump file to use data tools.", "error");
      return;
    }
    set({ dataTools: { rel: path } });
  },

  closeDataTools: () => set({ dataTools: null }),

  applyBigFileJobEvent: (type, payload) => {
    set((state) => ({ bigFileJob: reduceBigFileJobEvent(state.bigFileJob, type, payload) }));
  },

  applyCleanDump: async (rel, outRel, t) => {
    const operation = toolOperation.tryAcquire("SQL dump cleanup");
    if (!operation) {
      get().setStatus(`Wait for ${toolOperation.activeLabel() ?? "the current data tool"} to finish.`, "error");
      return;
    }
    set({ toolBusy: true });
    try {
      const sum = await Workspace.TransformDump(rel, outRel, t);
      set({ cleanDump: null });
      get().setStatus(`Wrote ${outRel} (${sum.replacements.toLocaleString()} replacements)`, "success");
      void get().refreshTree();
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    } finally {
      if (toolOperation.release(operation)) set({ toolBusy: false });
    }
  },

  closeToolResult: () => set({ toolResult: null }),
});
