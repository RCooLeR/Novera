import type { StateCreator } from "zustand";
import { Workspace, errMessage, type SearchResult } from "../../api/services";
import { workspaceFileStateGeneration, workspaceSearchRequests } from "../operations";
import { baseName, canReportWorkspaceDiagnostic } from "../reconcile";
import type { State } from "../storeTypes";

export interface SearchSlice {
  // search
  searchQuery: string;
  searchResults: SearchResult | null;
  searching: boolean;
  pendingReveal: { path: string; line: number; column: number } | null;
  // actions — search
  setSearchQuery: (query: string) => void;
  runSearch: (query: string) => Promise<void>;
  openFileAt: (path: string, line: number, column: number) => Promise<void>;
  clearReveal: () => void;
}

export const createSearchSlice: StateCreator<State, [], [], SearchSlice> = (set, get) => ({
  searchQuery: "",
  searchResults: null,
  searching: false,
  pendingReveal: null,

  setSearchQuery: (query: string) => {
    // Query ownership changes immediately, before the debounced backend call.
    // Clear the old snapshot so an A -> B -> A edit cannot expose or revive a
    // result produced by the first A request.
    workspaceSearchRequests.invalidate();
    set({ searchQuery: query, searchResults: null, searching: false });
  },

  runSearch: async (query: string) => {
    set({ searchQuery: query });
    const q = query.trim();
    if (!q) {
      workspaceSearchRequests.invalidate();
      set({ searchResults: null });
      return;
    }
    const requested = get();
    if (!requested.isOpen || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    const requestGeneration = workspaceSearchRequests.begin();
    const isCurrentSearch = () => {
      const current = get();
      return (
        workspaceSearchRequests.isCurrent(requestGeneration) &&
        current.workspaceInstanceId === workspaceInstanceId &&
        !current.workspaceTransitioning &&
        current.searchQuery === query
      );
    };
    set({ searching: true });
    try {
      const r = await Workspace.Search(q, false);
      // A path mutation locally remaps the previous snapshot. Never replace it
      // with a pre-mutation backend result that still contains old paths.
      if (isCurrentSearch() && workspaceFileStateGeneration === fileGeneration) set({ searchResults: r });
    } catch (e) {
      if (isCurrentSearch() && workspaceFileStateGeneration === fileGeneration) get().setStatus(errMessage(e), "error");
    } finally {
      if (isCurrentSearch()) set({ searching: false });
    }
  },

  openFileAt: async (path: string, line: number, column: number) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    await get().openFile(path, baseName(path));
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    // Line/column reveal only works in the Monaco editor. For tabular, binary, or
    // too-large targets there's no editor to reveal in — open them but tell the
    // user rather than silently dropping the navigation.
    const tab = get().tabs.find((t) => t.path === path);
    const navigable = tab?.kind === "file" && !tab.binary && !tab.tooLarge;
    if (!navigable) {
      get().setStatus("Opened — line navigation isn't available for this file type.", "info");
      return;
    }
    set({ pendingReveal: { path, line, column } });
  },

  clearReveal: () => set({ pendingReveal: null }),
});
