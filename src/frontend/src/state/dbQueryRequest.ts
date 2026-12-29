import type { StateCreator } from "zustand";
import { Db, errMessage, type DbQueryResult } from "../api/services";
import type { Sort } from "../lib/table/grid";
import type { State } from "./storeTypes";

/**
 * Synchronous single-flight ownership for one database tab. Requests outlive
 * view unmounts during tab changes. Closing the tab invalidates the owner.
 */
export class DbQueryRequestOwner {
  private generation = 0;
  private activeGeneration: number | null = null;
  private cancel?: () => PromiseLike<void> | void;

  tryBegin(): number | null {
    if (this.activeGeneration !== null) return null;
    const generation = ++this.generation;
    this.activeGeneration = generation;
    return generation;
  }

  isCurrent(generation: number): boolean {
    return this.activeGeneration === generation;
  }

  bind(generation: number, cancel: () => PromiseLike<void> | void) {
    if (this.isCurrent(generation)) this.cancel = cancel;
  }

  finish(generation: number): boolean {
    if (!this.isCurrent(generation)) return false;
    this.activeGeneration = null;
    this.cancel = undefined;
    return true;
  }

  async invalidate(): Promise<void> {
    this.generation++;
    this.activeGeneration = null;
    const cancel = this.cancel;
    this.cancel = undefined;
    await cancel?.();
  }
}

interface QueryTab {
  limit: number;
  sort: Sort;
  running: boolean;
  error: string;
  note: string;
  result: DbQueryResult | null;
  submitted: string;
  preview: string;
}

export const EMPTY_QUERY: QueryTab = {
  limit: 1000, sort: null, running: false, error: "", note: "", result: null, submitted: "", preview: "",
};

export interface DbQuerySlice {
  dbQueries: Record<string, QueryTab>;
  patchDbQuery: (id: string, patch: Partial<QueryTab>) => void;
  runDbQuery: (id: string) => Promise<void>;
  stopDbQuery: (id: string) => void;
}

// Results can each approach the bridge byte cap. Preserve controls and drafts
// on every tab, but retain only the four most recently completed result sets.
const MAX_RESULTS = 4;

export const createDbQuerySlice: StateCreator<State, [], [], DbQuerySlice> = (set, get, store) => {
  const owners = new Map<string, DbQueryRequestOwner>();
  const retained = new Set<string>();
  const cancel = (id: string) => {
    void owners.get(id)?.invalidate().catch((e) => get().setStatus(`Query cancellation failed: ${errMessage(e)}`, "error"));
  };

  // Editor tab management is shared across all file types. React unmount is
  // not a close signal: switching to another tab unmounts its predecessor.
  store.subscribe((state, previous) => {
    if (previous.tabs === state.tabs && previous.dbQueries === state.dbQueries) return;
    for (const id of Object.keys(previous.dbQueries)) {
      if (state.dbQueries[id]) continue;
      cancel(id);
      owners.delete(id);
      retained.delete(id);
    }
    if (previous.tabs === state.tabs) return;
    const queries = { ...state.dbQueries };
    let changed = false;
    for (const tab of previous.tabs) {
      if (tab.kind !== "db" || !tab.connId || !queries[tab.connId]) continue;
      if (state.tabs.some((next) => next.instanceId === tab.instanceId)) continue;
      delete queries[tab.connId];
      changed = true;
    }
    if (changed) set({ dbQueries: queries });
  });

  return {
    dbQueries: {},
    patchDbQuery: (id, patch) => set((state) => ({
      dbQueries: { ...state.dbQueries, [id]: { ...(state.dbQueries[id] ?? EMPTY_QUERY), ...patch } },
    })),
    runDbQuery: async (id) => {
      const state = get();
      const sql = state.dbSql[id] ?? "";
      const profile = state.dbProfiles.find((p) => p.id === id);
      if (!sql.trim() || profile?.kind !== "sqlite" || !state.tabs.some((t) => t.kind === "db" && t.connId === id)) return;
      const owner = owners.get(id) ?? new DbQueryRequestOwner();
      const request = owner.tryBegin();
      if (request === null) return;
      owners.set(id, owner);
      const limit = state.dbQueries[id]?.limit ?? EMPTY_QUERY.limit;
      retained.delete(id);
      state.patchDbQuery(id, { running: true, error: "", note: "", result: null, sort: null, submitted: sql });
      try {
        const call = Db.Query(id, sql, limit);
        owner.bind(request, () => call.cancel());
        const result = await call;
        if (!owner.finish(request)) return;
        retained.add(id);
        if (retained.size > MAX_RESULTS) {
          const oldest = retained.values().next().value!;
          retained.delete(oldest);
          state.patchDbQuery(oldest, { result: null, sort: null, note: "Result released to save memory. Run again to reload." });
        }
        state.patchDbQuery(id, { running: false, result });
        state.pushDbHistory(id, sql);
      } catch (e) {
        if (owner.finish(request)) state.patchDbQuery(id, { running: false, error: errMessage(e) });
      }
    },
    stopDbQuery: (id) => {
      if (!get().dbQueries[id]?.running) return;
      cancel(id);
      get().patchDbQuery(id, { running: false, note: "Query stopped." });
    },
  };
};
