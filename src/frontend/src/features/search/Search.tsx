import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, ChevronRight, Square } from "lucide-react";
import { useStore } from "../../state/store";
import type { SearchMatch } from "../../api/services";
import "./search.css";

function baseName(p: string): string {
  const i = p.lastIndexOf("/");
  return i >= 0 ? p.slice(i + 1) : p;
}
function dirName(p: string): string {
  const i = p.lastIndexOf("/");
  return i > 0 ? p.slice(0, i) : "";
}

function MatchText({ text, query, exact }: { text: string; query: string; exact: boolean }) {
  const needle = query.trim();
  // The preview can be a window on a very long line. Locate its visible
  // match independently of the absolute column that opens the editor.
  const start = exact ? text.indexOf(needle) : text.toLowerCase().indexOf(needle.toLowerCase());
  if (start < 0 || !needle) return <>{text.trim()}</>;
  const end = start + needle.length;
  const prefix = text.slice(0, start).trimStart();
  const context = Array.from(prefix);
  const lead = context.length > 20 ? "…" + context.slice(-16).join("") : prefix;
  return <>{lead}<mark>{text.slice(start, end)}</mark>{text.slice(end).trimEnd()}</>;
}

export default function Search() {
  const searchQuery = useStore((s) => s.searchQuery);
  const searchResults = useStore((s) => s.searchResults);
  const searching = useStore((s) => s.searching);
  const searchError = useStore((s) => s.searchError);
  const searchContentStale = useStore((s) => s.searchContentStale);
  const searchStale = useStore((s) => s.searchStale);
  const searchCaseSensitive = useStore((s) => s.searchCaseSensitive);
  const toggleSearchCase = useStore((s) => s.toggleSearchCase);
  const setSearchQuery = useStore((s) => s.setSearchQuery);
  const workspaceInstanceId = useStore((s) => s.workspaceInstanceId);
  const cancelSearch = useStore((s) => s.cancelSearch);
  const runSearch = useStore((s) => s.runSearch);
  const openFileAt = useStore((s) => s.openFileAt);

  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const debounce = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // Reflect each keystroke immediately (responsive input) but only walk the tree
  // after a short pause, so typing doesn't fire a full-workspace scan per key.
  const onChange = (value: string) => {
    setSearchQuery(value);
    if (debounce.current) clearTimeout(debounce.current);
    if (!value.trim()) return;
    debounce.current = setTimeout(() => {
      if (useStore.getState().workspaceInstanceId === workspaceInstanceId) void runSearch(value);
    }, 220);
  };
  useEffect(() => () => clearTimeout(debounce.current), [workspaceInstanceId]);

  // Prune collapse state whenever the result set changes — otherwise a path
  // collapsed in one query stays collapsed (or mis-keyed) across later queries.
  useEffect(() => setCollapsed({}), [searchResults]);

  // Group matches by file, preserving first-seen order.
  const groups = useMemo(() => {
    const map = new Map<string, SearchMatch[]>();
    for (const m of searchResults?.matches ?? []) {
      const arr = map.get(m.path);
      if (arr) arr.push(m);
      else map.set(m.path, [m]);
    }
    return Array.from(map.entries());
  }, [searchResults]);

  return (
    <div className="search">
      <form className="search__box" onSubmit={(event) => {
        event.preventDefault();
        clearTimeout(debounce.current);
        void runSearch(searchQuery);
      }}>
        <input
          type="search"
          className="search__input"
          value={searchQuery}
          spellCheck={false}
          aria-label="Search workspace"
          aria-busy={searching}
          placeholder="Search workspace…"
          onChange={(e) => onChange(e.target.value)}
        />
        {searching && (
          <button type="button" className="icon-btn" title="Stop search" aria-label="Stop search" onClick={() => {
            clearTimeout(debounce.current);
            cancelSearch();
          }}>
            <Square size={14} />
          </button>
        )}
        <button type="button" className="icon-btn search__case" title="Match case" aria-label="Match case" aria-pressed={searchCaseSensitive} onClick={() => {
          clearTimeout(debounce.current);
          toggleSearchCase();
        }}>Aa</button>
      </form>

      {searching && <div className="search__summary" role="status">Searching…</div>}
      {searchError && <div className="search__summary" role="alert">Search failed. {searchError}</div>}
      {searchContentStale && searchResults && !searching && <div className="search__summary" role="status">
        File contents changed during the search. These results may be out of date.
      </div>}
      {searchStale && <div className="search__summary" role="status">
        Workspace files changed during the search. <button type="button" className="btn btn--link" onClick={() => void runSearch(searchQuery)}>Search again</button>
      </div>}

      {searchResults && !searchStale && !searching && (
        <div className="search__summary" role="status" aria-live="polite">
          {searchResults.matches.length === 0
            ? "No matches in searched files"
            : `${searchResults.matches.length} result${searchResults.matches.length === 1 ? "" : "s"} in ${searchResults.fileCount} file${searchResults.fileCount === 1 ? "" : "s"}${searchResults.truncated ? " (truncated)" : ""}`}
          {!!searchResults.skipped && <span> · Skipped {searchResults.skipped} {searchResults.skipped === 1 ? "item" : "items"}</span>}
        </div>
      )}

      <details className="search__summary search__scope">
        <summary>Search scope</summary>
        Search skips unreadable files, binary files, files over 1 MiB, links and common dependency, output and cache folders.
        Each excluded folder counts once.
      </details>
      <div className="search__results" role="list" aria-label="Workspace search results" aria-busy={searching}>
        {!searchStale && !searching && groups.map(([path, matches]) => {
          const isCollapsed = collapsed[path];
          return (
            <div key={path} role="listitem">
              <button
                type="button"
                className="search__file"
                onClick={() => setCollapsed((c) => ({ ...c, [path]: !c[path] }))}
                title={path}
                aria-expanded={!isCollapsed}
              >
                {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                <span className="search__filename">{baseName(path)}</span>
                <span className="search__filedir">{dirName(path)}</span>
                <span className="search__count">{matches.length}</span>
              </button>
              {!isCollapsed &&
                matches.map((m, i) => (
                  <button
                    type="button"
                    key={`${m.line}:${m.column}:${i}`}
                    className="search__match"
                    onClick={() => void openFileAt(m.path, m.line, m.column)}
                    title={`${m.path}:${m.line}  ${m.text.trim()}`}
                    aria-label={`Open ${baseName(m.path)}, line ${m.line}: ${m.text.trim()}`}
                  >
                    <span className="search__line">{m.line}</span>
                    <span className="search__text">
                      <MatchText text={m.text} query={searchQuery} exact={searchCaseSensitive} />
                    </span>
                  </button>
                ))}
            </div>
          );
        })}
      </div>
    </div>
  );
}
