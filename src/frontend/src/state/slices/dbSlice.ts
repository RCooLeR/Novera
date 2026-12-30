import type { StateCreator } from "zustand";
import { Db, errMessage, type DbProfile, type DbTable, type DbTestResult } from "../../api/services";
import type { DbCredentialStatus } from "../../lib/db/dbCredential";
import { nextTabInstanceId } from "../operations";
import { inFlightDbCreates, enqueueDbMutation, loadAuthoritativeDatabaseState } from "../dbState";
import { createDbQuerySlice, type DbQuerySlice } from "../dbQueryRequest";
import type { Tab, State } from "../storeTypes";

export interface DbSlice extends DbQuerySlice {
  // database
  dbProfiles: DbProfile[];
  dbCredentialStatuses: Record<string, DbCredentialStatus>;
  dbError: string | null;
  activeDbId: string | null;
  dbTables: DbTable[];
  dbTablesError: string;
  dbTablesLoading: boolean; // tables for the active connection are being fetched
  dbSql: Record<string, string>;
  dbGeneratedSql: Record<string, string>;
  dbHistory: Record<string, string[]>;
  // actions — database
  loadDbProfiles: () => Promise<void>;
  saveDbProfile: (p: DbProfile) => Promise<DbProfile | null>;
  deleteDbProfile: (id: string) => Promise<void>;
  testDb: (id: string) => Promise<DbTestResult>;
  selectDb: (id: string) => Promise<void>;
  openDbTable: (id: string, table: DbTable) => Promise<void>;
  openDbQuery: (id: string) => void;
  setDbSql: (id: string, sql: string) => void;
  clearDbHistory: (id: string) => void;
  pushDbHistory: (id: string, sql: string) => void;
}

let dbSelectionGeneration = 0;
let dbPreviewRequestCounter = 0;
let latestDbPreviewRequest = 0;

export const createDbSlice: StateCreator<State, [], [], DbSlice> = (set, get, store) => ({
  ...createDbQuerySlice(set, get, store),
  dbProfiles: [],
  dbCredentialStatuses: {},
  dbError: null,
  activeDbId: null,
  dbTables: [],
  dbTablesError: "",
  dbTablesLoading: false,
  dbSql: {},
  dbGeneratedSql: {},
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
        if (p.id) {
          // An edit can retarget the same profile ID to a different database.
          // Keep the unsent draft, but discard old results and execution state.
          const { [p.id]: _query, ...dbQueries } = get().dbQueries;
          const { [p.id]: _history, ...dbHistory } = get().dbHistory;
          const tabs = get().tabs.map((tab) => tab.kind === "db" && tab.connId === p.id
            ? { ...tab, name: `${outcome.profile.name} · SQL` } : tab);
          set({ dbQueries, dbHistory, tabs });
        }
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
        const { [id]: _removed, ...dbSql } = st.dbSql;
        const { [id]: _preview, ...dbGeneratedSql } = st.dbGeneratedSql;
        const { [id]: _query, ...dbQueries } = st.dbQueries;
        const { [id]: _history, ...dbHistory } = st.dbHistory;
        set({
          tabs,
          dbSql,
          dbGeneratedSql,
          dbHistory,
          dbQueries,
          dbTablesError: st.activeDbId === id ? "" : st.dbTablesError,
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
      return res;
    } catch (e) {
      const message = errMessage(e);
      get().setStatus(message, "error");
      return { ok: false, message };
    }
  },

  selectDb: async (id: string) => {
    const generation = ++dbSelectionGeneration;
    latestDbPreviewRequest = ++dbPreviewRequestCounter;
    const profile = get().dbProfiles.find((p) => p.id === id);
    const supported = profile?.kind === "sqlite";
    set({ activeDbId: id, dbTables: [], dbTablesError: "", dbTablesLoading: supported });
    if (!supported) return;
    try {
      const tables = await Db.ListTables(id);
      if (dbSelectionGeneration === generation && get().activeDbId === id) {
        set({ dbTables: tables, dbTablesLoading: false });
      }
    } catch (e) {
      if (dbSelectionGeneration === generation && get().activeDbId === id) {
        set({ dbTablesLoading: false, dbTablesError: errMessage(e) });
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  openDbTable: async (id: string, table: DbTable) => {
    if (get().activeDbId !== id) return;
    const selectionGeneration = dbSelectionGeneration;
    const drafts = get().dbSql;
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
      if (get().dbSql !== drafts && !get().tabs.some((tab) => tab.kind === "db" && tab.connId === id)) return;
      get().openDbQuery(id);
      const draft = get().dbSql[id];
      if (draft?.trim() && draft !== sql) {
        get().patchDbQuery(id, { preview: sql });
      } else {
        set((st) => ({
          dbSql: { ...st.dbSql, [id]: sql },
          dbGeneratedSql: { ...st.dbGeneratedSql, [id]: sql },
        }));
        get().patchDbQuery(id, { preview: "" });
      }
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
    set({ activePath: key, activePane: "workspace", sidebarDrawerOpen: false });
  },

  setDbSql: (id: string, sql: string) => set((st) => ({ dbSql: { ...st.dbSql, [id]: sql } })),

  clearDbHistory: (id: string) => set((st) => {
    const { [id]: _removed, ...dbHistory } = st.dbHistory;
    return { dbHistory };
  }),

  pushDbHistory: (id: string, sql: string) =>
    set((st) => {
      const q = sql.trim();
      if (!q || q.length > 32_768) return {};
      const prev = (st.dbHistory[id] ?? []).filter((s) => s !== q);
      return { dbHistory: { ...st.dbHistory, [id]: [q, ...prev].slice(0, 20) } };
    }),
});
