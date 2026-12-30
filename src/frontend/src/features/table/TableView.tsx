import { useCallback, useEffect, useRef, useState } from "react";
import { Clipboard, Download, Loader2, Search } from "lucide-react";
import { Workspace, Shell, errMessage } from "../../api/services";
import { toCsv, nextSort, type Sort } from "../../lib/table/grid";
import { writeClipboardText } from "../../lib/ui/clipboard";
import { useStore } from "../../state/store";
import VirtualGrid from "../../components/VirtualGrid";
import { LatestWindowLoader } from "../../lib/async/latestWindowLoader";

const WINDOW = 800; // rows fetched per window
const MARGIN = 200; // rows loaded before the visible start, for scroll slack

// TableView previews large CSV/TSV/XLSX inputs with a sliding UI window: only
// ~one screenful (plus slack) is retained by this component. Browsing requests the visible
// window off disk (and a background TableInfo counts rows + builds a seek index
// so the scrollbar spans the whole file and jumps are fast); a filter or sort is
// computed over the whole file by the backend and served from cache.
export default function TableView({ rel, sourceVersion = 0 }: { rel: string; sourceVersion?: number }) {
  const openTableInViewer = useStore((s) => s.openTableInViewer);
  const setStatus = useStore((s) => s.setStatus);
  const [columns, setColumns] = useState<string[]>([]);
  const [sheet, setSheet] = useState("");
  const [detected, setDetected] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [capped, setCapped] = useState(false);
  const [columnsTruncated, setColumnsTruncated] = useState(false);
  const [countError, setCountError] = useState("");
  const [paged, setPaged] = useState(false);
  const [retry, setRetry] = useState(0);
  const [jump, setJump] = useState("");
  const previousPages = useRef<number[]>([]);
  const requestedStart = useRef(0);
  const previousQuery = useRef<string | null>(null);

  const [windowStart, setWindowStart] = useState(0);
  const [windowRows, setWindowRows] = useState<string[][]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [totalRows, setTotalRows] = useState(-1); // -1 = unknown (browse, still counting)
  const [loading, setLoading] = useState(false);

  const [filter, setFilter] = useState("");
  const [debFilter, setDebFilter] = useState("");
  const [delimiter, setDelimiter] = useState("");
  const [sort, setSort] = useState<Sort>(null);

  const sortCol = sort ? sort.col : -1;
  const sortDir = sort ? sort.dir : 1;
  const isDelimited = /\.(csv|tsv)$/i.test(rel);
  const filteringOrSorting = debFilter.trim() !== "" || sortCol >= 0;

  const fetchTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const windowLoader = useRef<LatestWindowLoader<Awaited<ReturnType<typeof Workspace.QueryTable>>> | null>(null);

  const query = useCallback(
    (offset: number) =>
      Workspace.QueryTable(rel, { offset, limit: WINDOW, filter: debFilter, sortCol, sortDir, delimiter }),
    // sourceVersion is intentionally part of the request identity. A watcher
    // event must refetch the same path/settings rather than reuse stale rows.
    [rel, debFilter, sortCol, sortDir, delimiter, sourceVersion],
  );

  // Debounce the filter so a full-file scan doesn't run on every keystroke.
  useEffect(() => {
    const id = setTimeout(() => setDebFilter(filter), 350);
    return () => clearTimeout(id);
  }, [filter]);

  // Reset + load the first window (and, for browse, the background row count)
  // whenever the file, filter, sort, or delimiter changes.
  useEffect(() => {
    let alive = true;
    let readerId: string | undefined;
    let pendingPage: ReturnType<typeof query> | undefined;
    let pendingCount: ReturnType<typeof Workspace.TableInfo> | undefined;
    const release = (id?: string) => {
      if (id) void Workspace.CloseTable(rel, id).catch((e) => setStatus(errMessage(e), "error"));
    };
    const identity = JSON.stringify([rel, debFilter, sortCol, sortDir, delimiter, retry]);
    const preservePosition = previousQuery.current === identity;
    previousQuery.current = identity;
    const start = preservePosition ? requestedStart.current : 0;
    if (!preservePosition) {
      previousPages.current = [];
      requestedStart.current = 0;
      setPaged(false);
    }
    setCapped(false);
    setColumnsTruncated(false);
    setCountError("");
    setSheet("");
    setDetected("");
    setJump("");
    clearTimeout(fetchTimer.current);
    setError("");
    setMessage("");
    // Keep the mounted scroller and its viewport for a source-only refresh.
    // Export remains disabled until the renewed window has finished loading.
    if (!preservePosition) {
      setColumns([]);
      setWindowRows([]);
      setWindowStart(0);
      setTotalRows(-1);
      setHasMore(false);
    }
    const loader = new LatestWindowLoader({
      query: async (offset) => {
        pendingPage = query(offset);
        const page = await pendingPage;
        pendingPage = undefined;
        // A browse response renews the reader lease even if React disposed
        // the originating view while the bridge call was still in flight.
        if (alive) readerId = page.readerId;
        else release(page.readerId);
        return page;
      },
      loaded: (p, offset) => {
        if (offset > 0 && !p.rows.length && p.totalRows >= 0 && offset >= p.totalRows) {
          setTotalRows(p.totalRows);
          requestedStart.current = Math.max(0, p.totalRows - 1);
          windowLoader.current?.request(Math.max(0, p.totalRows - WINDOW));
          return;
        }
        if (p.hasMore && p.rows.length < WINDOW) {
          // A byte-limited page may be smaller than one screen. Keep one
          // bounded page and navigate by actual returned lengths, never by
          // the requested limit or a fixed scroll margin.
          if (!p.rows.length) {
            setError("No rows fit in the preview window.");
            return;
          }
          setPaged(true);
          if (requestedStart.current >= offset + p.rows.length) {
            windowLoader.current?.request(requestedStart.current);
            return;
          }
        }
        setError("");
        setColumns(p.columns);
        setSheet(p.sheet);
        setDetected(p.delimiter);
        setCapped(p.capped);
        setColumnsTruncated(Boolean(p.columnsTruncated));
        setMessage(p.message);
        setWindowRows(p.rows);
        setWindowStart(offset);
        setHasMore(p.hasMore);
        if (p.totalRows >= 0) setTotalRows(p.totalRows);
        else if (!p.hasMore && (offset === 0 || p.rows.length > 0)) setTotalRows(offset + p.rows.length);
      },
      failed: (e) => setError(errMessage(e)),
      loading: setLoading,
    });
    windowLoader.current = loader;
    loader.request(preservePosition && paged ? start : Math.max(0, start - MARGIN));
    if (!filteringOrSorting) {
      pendingCount = Workspace.TableInfo(rel, delimiter);
      pendingCount
        .then((info) => {
          if (alive) setTotalRows(info.rows);
        })
        .catch((e) => { if (alive) setCountError(errMessage(e)); });
    }
    return () => {
      alive = false;
      loader.dispose();
      void pendingPage?.cancel?.();
      void pendingCount?.cancel?.();
      release(readerId);
      windowLoader.current = null;
      clearTimeout(fetchTimer.current);
    };
  }, [query, filteringOrSorting, rel, delimiter, setStatus, retry]);

  const onVisibleRange = useCallback(
    (start: number, end: number) => {
      clearTimeout(fetchTimer.current);
      requestedStart.current = start;
      if (start >= windowStart && end <= windowStart + windowRows.length) return; // covered
      let offset = Math.max(0, start - MARGIN);
      if (offset === windowStart && windowRows.length > 0) {
        if (start <= windowStart || !hasMore) return;
        offset = start;
      }
      // Capture this query's loader. A timer that races effect cleanup cannot
      // issue the previous filter's offset against a replacement query.
      const loader = windowLoader.current;
      fetchTimer.current = setTimeout(() => loader?.request(offset), 90);
    },
    [windowStart, windowRows.length, hasMore],
  );

  const baseName = (rel.split(/[\\/]/).pop() || "data").replace(/\.[^.]+$/, "");
  const first = windowStart + 1;
  const last = windowStart + windowRows.length;
  const scope = `rows ${first.toLocaleString()}–${last.toLocaleString()} · ${columns.length} columns`;
  const canExport = windowRows.length > 0 && !loading && !error && filter === debFilter;
  const goTo = (offset: number, back = false) => {
    if (!back) previousPages.current = [...previousPages.current.slice(-49), windowStart];
    requestedStart.current = offset;
    windowLoader.current?.request(offset);
    setJump("");
  };
  const copyCsv = async () => {
    try {
      const csv = toCsv(columns, windowRows);
      await writeClipboardText(csv.text);
      setStatus(`${csv.notice}Copied ${scope} as CSV.`, "success");
    } catch (error) {
      setStatus(errMessage(error), "error");
    }
  };
  const exportCsv = async () => {
    try {
      const csv = toCsv(columns, windowRows);
      const path = await Shell.SaveTextFile(`${baseName}-rows-${first}-${last}.csv`, csv.text);
      if (path) setStatus(`${csv.notice}Exported ${scope} to ${path}`, "success");
    } catch (e) {
      setStatus(errMessage(e), "error");
    }
  };

  // Virtualize over the exact total when known; until the background count lands,
  // use a provisional total that grows with the frontier so forward scroll works.
  const effectiveTotal = totalRows >= 0 ? totalRows : windowStart + windowRows.length + (hasMore ? WINDOW : 0);
  const countLabel =
    totalRows >= 0
      ? `${totalRows.toLocaleString()} row${totalRows === 1 ? "" : "s"}${capped ? " (capped — narrow the filter)" : ""}`
      : countError ? "Total unavailable" : "Counting rows…";

  return (
    <div className="dbq">
      <div className="dbq__bar">
        <span className="dbq__filterwrap">
          <Search size={13} className="dbq__filtericon" aria-hidden focusable={false} />
          <input
            className="dbq__filter"
            value={filter}
            spellCheck={false}
            aria-label="Filter rows"
            placeholder="Filter rows…"
            onChange={(e) => setFilter(e.target.value)}
          />
        </span>
        {isDelimited && (
          <select className="dbq__limit" value={delimiter} onChange={(e) => setDelimiter(e.target.value)} title="Field separator">
            <option value="">{detected ? `Auto (${detected})` : "Auto"}</option>
            <option value="comma">Comma ,</option>
            <option value="semicolon">Semicolon ;</option>
            <option value="tab">Tab ⇥</option>
            <option value="pipe">Pipe |</option>
          </select>
        )}
        {loading && <Loader2 size={13} className="spin" />}
        <span className="dbq__meta">
          {sheet ? `${sheet} · ` : ""}
          {countLabel}
        </span>
        {sort && <button className="btn" onClick={() => setSort(null)}>Clear sort</button>}
        {isDelimited && (error || countError) && (
          <button type="button" className="btn" onClick={() => openTableInViewer(rel)}>Open in large-file viewer</button>
        )}
      </div>
      {windowRows.length > 0 && !error && (
        <div className="dbq__bar">
          <span className="dbq__meta">Window · {scope}</span>
          <button className="btn" disabled={!canExport} onClick={() => void copyCsv()} title={`Copy ${scope} as CSV`}>
            <Clipboard size={13} /> Copy window
          </button>
          <button className="btn" disabled={!canExport} onClick={() => void exportCsv()} title={`Export ${scope} as CSV`}>
            <Download size={13} /> Export window
          </button>
        </div>
      )}
      {paged && !error && (
        <form className="dbq__bar" onSubmit={(e) => {
          e.preventDefault();
          if (!loading && Number(jump) >= 1) goTo(Number(jump) - 1);
        }}>
          <span className="dbq__meta">Wide rows · paged</span>
          <button type="button" className="btn" disabled={!windowStart || loading}
            onClick={() => goTo(previousPages.current.pop() ?? 0, true)}>Previous</button>
          <button type="button" className="btn" disabled={!hasMore || loading || (totalRows >= 0 && last >= totalRows)}
            onClick={() => goTo(last)}>Next</button>
          <input className="dbq__limit dbq__jump" type="number" aria-label="Go to row" placeholder="Row"
            required min={1} max={totalRows > 0 ? totalRows : last} value={jump} onChange={(e) => setJump(e.target.value)} />
          <button type="submit" className="btn" disabled={loading || !jump}>Go</button>
        </form>
      )}
      {countError && totalRows < 0 && countError !== error && (
        <div className="dbq__warning" role="status">Row count unavailable. {countError}</div>
      )}
      {columnsTruncated && <div className="dbq__warning" role="status">Extra fields omitted. Preview and export cover the first {columns.length} columns.</div>}
      {message && windowRows.length > 0 && <div className="dbq__warning" role="status">{message}</div>}
      <div className="dbq__results">
        {error ? (
          <div className="dbq__error" role="alert">
            {error} <button className="btn" onClick={() => setRetry((v) => v + 1)}>Retry</button>
          </div>
        ) : message && windowRows.length === 0 ? (
          <div className="dbq__hint">{message}</div>
        ) : columns.length === 0 ? (
          <div className="dbq__hint">Loading…</div>
        ) : (
          <VirtualGrid
            key={paged ? windowStart : "scroll"}
            columns={columns}
            rows={windowRows}
            windowStart={paged ? 0 : windowStart}
            rowOffset={paged ? windowStart : 0}
            totalRows={paged ? undefined : effectiveTotal}
            sort={sort}
            onSort={(i) => setSort((s) => nextSort(s, i))}
            onVisibleRange={onVisibleRange}
            rainbow={isDelimited}
          />
        )}
      </div>
    </div>
  );
}
