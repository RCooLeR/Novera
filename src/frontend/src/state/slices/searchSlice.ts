import type { StateCreator } from "zustand";
import { Workspace, errMessage, type SearchResult } from "../../api/services";
import { workspaceFileStateGeneration, workspacePathStateGeneration, workspaceSearchRequests } from "../operations";
import { baseName, canReportWorkspaceDiagnostic } from "../reconcile";
import type { State } from "../storeTypes";
import { LatestRequest } from "../../lib/async/latestRequest";

const revealRequests = new LatestRequest();

export interface SearchSlice {
  // search
  searchQuery: string;
  searchResults: SearchResult | null;
  searchError: string | null;
  searchStale: boolean;
  searchContentStale: boolean;
  searchCaseSensitive: boolean;
  searching: boolean;
  pendingReveal: { path: string; line: number; column: number } | null;
  // actions — search
  setSearchQuery: (query: string) => void;
  toggleSearchCase: () => void;
  cancelSearch: () => void;
  runSearch: (query: string) => Promise<void>;
  openFileAt: (path: string, line: number, column: number) => Promise<void>;
  clearReveal: () => void;
}

export const createSearchSlice: StateCreator<State, [], [], SearchSlice> = (set, get) => ({
  searchQuery: "",
  searchResults: null,
  searchError: null,
  searchStale: false,
  searchContentStale: false,
  searchCaseSensitive: false,
  searching: false,
  pendingReveal: null,

  setSearchQuery: (query: string) => {
    // Query ownership changes immediately, before the debounced backend call.
    // Clear the old snapshot so an A -> B -> A edit cannot expose or revive a
    // result produced by the first A request.
    workspaceSearchRequests.invalidate();
    set({ searchQuery: query, searchResults: null, searchError: null, searchStale: false, searchContentStale: false, searching: false });
  },

  cancelSearch: () => {
    workspaceSearchRequests.invalidate();
    set({ searching: false, searchResults: null, searchError: null, searchStale: false, searchContentStale: false });
  },

  toggleSearchCase: () => {
    const { searchQuery, searchCaseSensitive } = get();
    set({ searchCaseSensitive: !searchCaseSensitive, searchResults: null });
    void get().runSearch(searchQuery);
  },

  runSearch: async (query: string) => {
    set({ searchQuery: query });
    const q = query.trim();
    if (!q) {
      workspaceSearchRequests.invalidate();
      set({ searchResults: null, searchError: null, searchStale: false, searchContentStale: false, searching: false });
      return;
    }
    const requested = get();
    if (!requested.isOpen || requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspacePathStateGeneration;
    const contentGeneration = workspaceFileStateGeneration;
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
    set({ searching: true, searchError: null, searchStale: false, searchContentStale: false });
    try {
      const r = await workspaceSearchRequests.track(requestGeneration, Workspace.Search(q, requested.searchCaseSensitive));
      // A path mutation locally remaps the previous snapshot. Never replace it
      // with a pre-mutation backend result that still contains old paths.
      if (isCurrentSearch() && workspacePathStateGeneration === fileGeneration) set({ searchResults: r });
    } catch (e) {
      if (isCurrentSearch() && workspacePathStateGeneration === fileGeneration) {
        set({ searchError: errMessage(e), searchResults: null });
      }
    } finally {
      if (isCurrentSearch()) set({ searching: false, searchStale: workspacePathStateGeneration !== fileGeneration,
        searchContentStale: workspacePathStateGeneration === fileGeneration && workspaceFileStateGeneration !== contentGeneration });
    }
  },

  openFileAt: async (path: string, line: number, column: number) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    const request = revealRequests.begin();
    set({ pendingReveal: null });
    await get().openFile(path, baseName(path));
    if (!revealRequests.isCurrent(request) || !canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    // Line/column reveal only works in the Monaco editor. For tabular, binary, or
    // too-large targets there's no editor to reveal in — open them but tell the
    // user rather than silently dropping the navigation.
    const tab = get().tabs.find((t) => t.path === path);
    if (!tab || get().activePath !== path) return;
    const navigable = tab.kind === "file" && !tab.binary && !tab.tooLarge;
    if (!navigable) {
      get().setStatus("Opened — line navigation isn't available for this file type.", "info");
      return;
    }
    set({ pendingReveal: { path, line, column } });
  },

  clearReveal: () => set({ pendingReveal: null }),
});
