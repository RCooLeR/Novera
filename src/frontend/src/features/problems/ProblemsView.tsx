import { useEffect } from "react";
import { AlertTriangle, CircleAlert, Info, RefreshCw, Square } from "lucide-react";
import { useStore } from "../../state/store";
import "./problems.css";

function icon(severity: string) {
  if (severity === "error") return <CircleAlert size={14} color="var(--red)" />;
  if (severity === "warning") return <AlertTriangle size={14} color="var(--amber)" />;
  return <Info size={14} color="var(--text-muted)" />;
}

export default function ProblemsView() {
  const diagnostics = useStore((s) => s.diagnostics);
  const loading = useStore((s) => s.loadingDiagnostics);
  const diagnosticsError = useStore((s) => s.diagnosticsError);
  const canScan = useStore((s) => s.isOpen && !s.workspaceTransitioning);
  const cancelDiagnostics = useStore((s) => s.cancelDiagnostics);
  const runDiagnostics = useStore((s) => s.runDiagnostics);
  const openFileAt = useStore((s) => s.openFileAt);

  useEffect(() => {
    if (canScan && !diagnostics && !diagnosticsError && !loading) void runDiagnostics();
  }, [canScan, diagnostics, diagnosticsError, loading, runDiagnostics]);

  const items = diagnostics?.items ?? [];
  const files = diagnostics?.fileCount ?? 0;
  const summary = items.length === 0
    ? "No problems detected in scanned files"
    : `${items.length} item${items.length === 1 ? "" : "s"} in ${files} file${files === 1 ? "" : "s"}`;

  return (
    <div className="problems">
      <div className="problems__bar">
        <span className="problems__summary" role="status" aria-live="polite">
          {loading ? "Scanning…" : diagnosticsError || (diagnostics ? summary : "Scan workspace for problems")}
          {!loading && diagnostics?.truncated && " (truncated)"}
          {!loading && !!diagnostics?.skipped && <span> · Skipped {diagnostics.skipped} {diagnostics.skipped === 1 ? "item" : "items"}</span>}
        </span>
        {loading ? (
          <button type="button" className="icon-btn" title="Stop scan" aria-label="Stop scan" onClick={cancelDiagnostics}>
            <Square size={14} />
          </button>
        ) : (
          <button type="button" className="icon-btn" title="Rescan" aria-label="Rescan workspace for problems"
            disabled={!canScan} onClick={() => void runDiagnostics()}>
            <RefreshCw size={14} />
          </button>
        )}
      </div>
      <div className="problems__list">
        {items.map((d, i) => (
          <button
            type="button"
            key={`${d.path}:${d.line}:${d.column}:${d.kind}:${i}`}
            className="problems__item"
            onClick={() => void openFileAt(d.path, d.line, d.column)}
            title={`${d.path}:${d.line}`}
            aria-label={`Open ${d.severity} ${d.kind} in ${d.path}, line ${d.line}: ${d.message}`}
          >
            {icon(d.severity)}
            <span className="problems__kind">{d.kind}</span>
            <span className="problems__msg">{d.message}</span>
            <span className="problems__loc">
              {d.path}:{d.line}
            </span>
          </button>
        ))}
      </div>
    </div>
  );
}
