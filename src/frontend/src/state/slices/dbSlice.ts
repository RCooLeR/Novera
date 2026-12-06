import type { StateCreator } from "zustand";
import { Db, errMessage, type DbProfile, type DbTable } from "../../api/services";
import type { DbCredentialStatus } from "../../lib/db/dbCredential";
import { nextTabInstanceId } from "../operations";
import { inFlightDbCreates, enqueueDbMutation, loadAuthoritativeDatabaseState } from "../dbState";
import type { Tab, State } from "../storeTypes";

export interface DbSlice {
  // database
  dbProfiles: DbProfile[];
  dbCredentialStatuses: Record<string, DbCredentialStatus>;
  dbError: string | null;
  activeDbId: string | null;
  dbTables: DbTable[];
  dbTablesLoading: boolean; // tables for the active connection are being fetched
  dbSql: Record<string, string>;
  dbHistory: Record<string, string[]>;
  // actions — database
  loadDbProfiles: () => Promise<void>;
  saveDbProfile: (p: DbProfile) => Promise<DbProfile | null>;
  deleteDbProfile: (id: string) => Promise<void>;
  testDb: (id: string) => Promise<void>;
  selectDb: (id: string) => Promise<void>;
  openDbTable: (id: string, table: DbTable) => Promise<void>;
  openDbQuery: (id: string) => void;
  setDbSql: (id: string, sql: string) => void;
  pushDbHistory: (id: string, sql: string) => void;
}

let dbSelectionGeneration = 0;
let dbPreviewRequestCounter = 0;
let latestDbPreviewRequest = 0;

export const createDbSlice: StateCreator<State, [], [], DbSlice> = (set, get) => ({
  dbProfiles: [],
  dbCredentialStatuses: {},
  dbError: null,
  activeDbId: null,
  dbTables: [],
  dbTablesLoading: false,
  dbSql: {},
  dbHistory: {},

  loadDbProfiles: async () => {
    try {
      const loaded = await loadAuthoritativeDatabaseState();
      set({ dbProfiles: loaded.profiles, dbCredentialStatuses: loaded.credentialStatuses, dbError: loaded.loadError });
      if (loaded.loadError) get().setStatus(loaded.loadError, "error");
      else if (loaded.credentialStatusError) get().setStatus(loaded.credentialStatusError, "error");
    } catch (e) {
      // Retain the last visible profile list, but discard all credential claims.
      set({ dbCredentialStatuses: {}, dbError: "Saved database connections could not be refreshed. Profile changes are disabled." });
      get().setStatus(errMessage(e), "error");
    }
  },

  saveDbProfile: (p: DbProfile) => {
    if (!p.id) {
      const existing = inFlightDbCreates.get(p);
      if (existing) return existing;
    }
    const operation = enqueueDbMutation(async () => {
      if (get().dbError) {
        get().setStatus(get().dbError!, "error");
        return null;
      }
      try {
        const outcome = await Db.SaveProfileReconciled(p);
        await get().loadDbProfiles();
        if (outcome.finalizationWarning) get().setStatus(outcome.finalizationWarning, "error");
        return outcome.profile;
      } catch (e) {
        // Re-read even after rejection. This reconciles a forward commit from
        // an older backend instead of leaving a retryable empty-id draft.
        await get().loadDbProfiles();
        get().setStatus(errMessage(e), "error");
        return null;
      }
    });
    if (p.id) return operation;
    const tracked = operation.finally(() => {
      if (inFlightDbCreates.get(p) === tracked) inFlightDbCreates.delete(p);
    });
    inFlightDbCreates.set(p, tracked);
    return tracked;
  },

  deleteDbProfile: async (id: string) => {
    return enqueueDbMutation(async () => {
      if (get().dbError) {
        get().setStatus(get().dbError!, "error");
        return;
      }
      try {
        const outcome = await Db.DeleteProfileReconciled(id);
        if (!outcome.deleted) throw new Error("The database connection was not deleted.");
      const st = get();
      const tabs = st.tabs.filter((t) => t.path !== `db:${id}`);
      const { [id]: _removed, ...dbSql } = st.dbSql; // drop the dead id's SQL draft
      set({
        tabs,
        dbSql,
        activeDbId: st.activeDbId === id ? null : st.activeDbId,
        dbTables: st.activeDbId === id ? [] : st.dbTables,
        // Clear the loading flag too — otherwise an in-flight selectDb for this id
        // resolves into a now-false activeDbId guard and leaves it stuck true.
        dbTablesLoading: st.activeDbId === id ? false : st.dbTablesLoading,
        // Fall back to the last remaining tab (same rule confirmDelete uses).
        activePath: st.activePath === `db:${id}` ? (tabs[tabs.length - 1]?.path ?? null) : st.activePath,
      });
        await get().loadDbProfiles();
        if (outcome.finalizationWarning) get().setStatus(outcome.finalizationWarning, "error");
      } catch (e) {
        await get().loadDbProfiles();
        get().setStatus(errMessage(e), "error");
      }
    });
  },

  testDb: async (id: string) => {
    try {
      const res = await Db.TestProfile(id);
      get().setStatus(res.message, res.ok ? "success" : "error");
    } catch (e) {
      get().setStatus(errMessage(e), "error");
    }
  },

  selectDb: async (id: string) => {
    const generation = ++dbSelectionGeneration;
    latestDbPreviewRequest = ++dbPreviewRequestCounter;
    set({ activeDbId: id, dbTables: [], dbTablesLoading: true });
    try {
      const tables = await Db.ListTables(id);
      if (dbSelectionGeneration === generation && get().activeDbId === id) {
        set({ dbTables: tables, dbTablesLoading: false });
      }
    } catch (e) {
      if (dbSelectionGeneration === generation && get().activeDbId === id) {
        set({ dbTablesLoading: false });
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  openDbTable: async (id: string, table: DbTable) => {
    if (get().activeDbId !== id) return;
    const selectionGeneration = dbSelectionGeneration;
    const previewRequest = ++dbPreviewRequestCounter;
    latestDbPreviewRequest = previewRequest;
    try {
      // Identifier quoting belongs to the backend because it owns the profile's
      // SQL dialect. The renderer passes schema/table identity as data only.
      const sql = await Db.BuildTableQuery(id, table.schema, table.name, 100);
      if (
        dbSelectionGeneration !== selectionGeneration ||
        latestDbPreviewRequest !== previewRequest ||
        get().activeDbId !== id
      ) {
        return;
      }
      get().setDbSql(id, sql);
      get().openDbQuery(id);
    } catch (e) {
      if (
        dbSelectionGeneration === selectionGeneration &&
        latestDbPreviewRequest === previewRequest &&
        get().activeDbId === id
      ) {
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  openDbQuery: (id: string) => {
    const key = `db:${id}`;
    const st = get();
    if (!st.tabs.find((t) => t.path === key)) {
      const prof = st.dbProfiles.find((p) => p.id === id);
      const tab: Tab = {
        instanceId: nextTabInstanceId(),
        path: key,
        name: `${prof?.name ?? "Query"} · SQL`,
        kind: "db",
        connId: id,
        language: "sql",
        content: "",
        savedContent: "",
        revision: "",
        binary: false,
        tooLarge: false,
      };
      set({ tabs: [...st.tabs, tab] });
    }
    set({ activePath: key });
  },

  setDbSql: (id: string, sql: string) => set((st) => ({ dbSql: { ...st.dbSql, [id]: sql } })),

  pushDbHistory: (id: string, sql: string) =>
    set((st) => {
      const q = sql.trim();
      if (!q) return {};
      const prev = (st.dbHistory[id] ?? []).filter((s) => s !== q);
      return { dbHistory: { ...st.dbHistory, [id]: [q, ...prev].slice(0, 20) } };
    }),
});
