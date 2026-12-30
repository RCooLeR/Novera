import { useMemo, useRef, useState } from "react";
import { Clipboard, Database, Download, History, Loader2, Play, Square } from "lucide-react";
import { Shell, errMessage } from "../../api/services";
import { toCsv, sortIndices, nextSort } from "../../lib/table/grid";
import { writeClipboardText } from "../../lib/ui/clipboard";
import { useStore } from "../../state/store";
import { EMPTY_QUERY } from "../../state/dbQueryRequest";
import VirtualGrid from "../../components/VirtualGrid";
import ConfirmModal from "../../components/ConfirmModal";

const NO_HISTORY: readonly string[] = [];

function truncationLabel(reason: string): string {
  if (reason === "row_limit") return "row limit reached";
  if (reason === "byte_limit") return "result byte limit reached";
  if (reason === "value_limit") return "SQLite value limit reached";
  return "truncated";
}

export default function DbQueryView({ connId }: { connId: string }) {
  const profile = useStore((s) => s.dbProfiles.find((p) => p.id === connId));
  const sql = useStore((s) => s.dbSql[connId] ?? "");
  const setDbSql = useStore((s) => s.setDbSql);
  const history = useStore((s) => s.dbHistory[connId] ?? NO_HISTORY);
  const clearHistory = useStore((s) => s.clearDbHistory);
  const setStatus = useStore((s) => s.setStatus);
  const run = useStore((s) => s.runDbQuery);
  const stop = useStore((s) => s.stopDbQuery);
  const patch = useStore((s) => s.patchDbQuery);
  const { result, submitted, running, error, note, limit, sort, preview } = useStore((s) => s.dbQueries[connId] ?? EMPTY_QUERY);
  const [showHistory, setShowHistory] = useState(false);
  const historyButton = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const supported = profile?.kind === "sqlite";
  const stale = submitted !== sql;

  // Keep both masks aligned with the exported and displayed sort order.
  const ordered = useMemo(() => {
    if (!result) return null;
    const order = sortIndices(result.rows, sort);
    return {
      rows: order.map((i) => result.rows[i]),
      nulls: order.map((i) => result.nulls?.[i] ?? []),
      binary: order.map((i) => result.binary?.[i] ?? []),
      clipped: order.map((i) => result.clipped?.[i] ?? []),
      hasClippedCells: result.clipped?.some((row) => row.some(Boolean)) ?? false,
    };
  }, [result, sort]);

  const saveCsv = async (copy: boolean) => {
    if (!result || !ordered || ordered.hasClippedCells) return;
    try {
      const csv = toCsv(result.columns, ordered.rows, ordered.nulls);
      if (copy) {
        await writeClipboardText(csv.text);
        setStatus(`${csv.notice}Copied ${result.rowCount} result rows as CSV.`, "success");
      } else {
        const path = await Shell.SaveTextFile(result.truncated ? "query-results-partial.csv" : "query-results.csv", csv.text);
        if (path) setStatus(`${csv.notice}Exported ${result.rowCount} rows to ${path}`, "success");
      }
    } catch (e) {
      setStatus(errMessage(e), "error");
    }
  };

  const loadSql = (next: string) => {
    setShowHistory(false);
    if (sql.trim() && sql !== next) {
      patch(connId, { preview: next });
    } else {
      setDbSql(connId, next);
      editor.current?.focus();
    }
  };

  return (
    <div className="dbq">
      <div className="dbq__editor">
        <div className="dbq__context">
          <Database size={14} aria-hidden />
          <strong title={profile?.file || profile?.name}>{profile?.name ?? "SQL"}</strong>
          <span>{supported ? "SQLite · Read-only" : profile ? "Connection test only" : "Connection unavailable"}</span>
        </div>
        <textarea
          ref={editor}
          className="dbq__sql"
          aria-label="SQL query"
          value={sql}
          spellCheck={false}
          placeholder="SELECT * FROM …"
          onChange={(e) => setDbSql(connId, e.target.value)}
          onKeyDown={(e) => {
            if ((e.ctrlKey || e.metaKey) && e.key === "Enter" && !e.nativeEvent.isComposing) {
              e.preventDefault();
              if (supported && !running) void run(connId);
            }
          }}
        />
        <div className="dbq__bar">
          {running ? (
            <button className="btn dbq__stop" onClick={() => stop(connId)}>
              <Square size={12} /> Stop
            </button>
          ) : (
            <button className="btn btn--primary" title="Run query (Ctrl or ⌘ + Enter)" onClick={() => void run(connId)} disabled={!supported || !sql.trim()}>
              <Play size={13} /> Run
            </button>
          )}
          <select className="dbq__limit" disabled={running} value={limit} onChange={(e) => patch(connId, { limit: Number(e.target.value) })} aria-label="Maximum rows">
            {[100, 1000, 2500, 5000].map((count) => <option key={count} value={count}>{count} rows</option>)}
          </select>
          <div
            className="dbq__histwrap"
            onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) setShowHistory(false); }}
            onKeyDown={(e) => {
              if (e.key === "Escape" && showHistory) {
                e.stopPropagation();
                setShowHistory(false);
                historyButton.current?.focus();
              }
            }}
          >
            <button ref={historyButton} className="btn" title="Query history" aria-expanded={showHistory}
              disabled={history.length === 0} onClick={() => setShowHistory((v) => !v)}>
              <History size={14} /> History
            </button>
            {showHistory && history.length > 0 && (
              <div className="dbq__history">
                {history.map((q, i) => (
                  <button key={i} className="dbq__historyitem" title={q} onClick={() => loadSql(q)}>
                    {q.replace(/\s+/g, " ").slice(0, 100)}
                  </button>
                ))}
                <button className="btn" onClick={() => { clearHistory(connId); setShowHistory(false); editor.current?.focus(); }}>
                  Clear history
                </button>
              </div>
            )}
          </div>
        </div>
      </div>

      {result && (
        <div className="dbq__bar">
          <span className="dbq__meta" role="status">
            {result.rowCount} row{result.rowCount === 1 ? "" : "s"} · {result.elapsedMs} ms
            {result.truncated && <strong> · Partial ({truncationLabel(result.truncationReason)})</strong>}
            {stale && <strong> · Results for previous SQL</strong>}
          </span>
          {ordered?.hasClippedCells && (
            <span className="dbq__meta" role="status">Some values are clipped. To copy or export, narrow the query or select fewer columns.</span>
          )}
          {result.rows.length > 0 && !ordered?.hasClippedCells && (
            <>
              <button className="btn" onClick={() => void saveCsv(true)} title="Copy CSV with binary values in hex and SQL NULLs as empty fields.">
                <Clipboard size={13} /> Copy{result.truncated ? " partial" : ""}
              </button>
              <button className="btn" onClick={() => void saveCsv(false)} title="Export CSV with binary values in hex and SQL NULLs as empty fields.">
                <Download size={13} /> Export{result.truncated ? " partial" : ""}
              </button>
            </>
          )}
        </div>
      )}
      <div className="dbq__results" aria-busy={running}>
        {running ? (
          <div className="dbq__hint" role="status"><Loader2 size={14} className="spin" /> Running{stale ? " previous SQL" : ""}…</div>
        ) : error ? (
          <div className="dbq__error" role="alert">{stale && "Previous SQL · "}{error}</div>
        ) : result && ordered ? (
          <VirtualGrid columns={result.columns} rows={ordered.rows} nulls={ordered.nulls} binary={ordered.binary} clipped={ordered.clipped}
            sort={sort} onSort={(i) => patch(connId, { sort: nextSort(sort, i) })} />
        ) : (
          <div className="dbq__hint" role="status">
            {note || (supported ? "Run a SELECT or WITH query with Ctrl or ⌘ + Enter." : "Choose a SQLite connection to run queries.")}
          </div>
        )}
      </div>
      {preview && (
        <ConfirmModal title="Replace the current SQL draft?" confirmLabel="Replace draft" cancelLabel="Keep draft" danger
          body={<pre className="dbq__preview">{preview}</pre>}
          onCancel={() => patch(connId, { preview: "" })}
          onConfirm={() => {
            setDbSql(connId, preview);
            patch(connId, { preview: "" });
          }}
        />
      )}
    </div>
  );
}
