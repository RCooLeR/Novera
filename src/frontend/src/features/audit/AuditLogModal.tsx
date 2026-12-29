import { useRef, useState } from "react";
import { Check, RefreshCw, ShieldCheck, X } from "lucide-react";
import { useStore } from "../../state/store";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import "./audit.css";

function decisionClass(decision: string): string {
  if (decision === "denied") return "audit__badge audit__badge--denied";
  if (decision === "approved") return "audit__badge audit__badge--approved";
  return "audit__badge audit__badge--auto";
}

function AuditTime({ value }: { value: string }) {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return <>{value}</>;
  return <time dateTime={value}>{date.toLocaleTimeString()}<span>{date.toLocaleDateString()}</span></time>;
}

function AuditTarget({ summary }: { summary: string }) {
  const match = /^(Folder [a-f0-9]{12})(?: · (.*))?$/u.exec(summary);
  if (!match) return <>{summary || "—"}</>;
  return <>{match[2]}<span className="audit__folder">{match[1]}</span></>;
}

export default function AuditLogModal() {
  const open = useStore((s) => s.auditOpen);
  const entries = useStore((s) => s.auditEntries);
  const loading = useStore((s) => s.auditLoading);
  const error = useStore((s) => s.auditError);
  const [confirming, setConfirming] = useState(false);
  const closeLog = useStore((s) => s.closeAuditLog);
  const clear = useStore((s) => s.clearAuditLog);
  const streaming = useStore((s) => s.chatStreaming);
  const close = () => {
    setConfirming(false);
    closeLog();
  };
  const reload = useStore((s) => s.openAuditLog);
  const closeRef = useRef<HTMLButtonElement | null>(null);
  const dialogRef = useDialogFocus(open, close, closeRef);

  if (!open) return null;

  return (
    <div className="modal-overlay" onMouseDown={close}>
      <div
        ref={dialogRef}
        className="modal toolsmodal audit"
        role="dialog"
        aria-modal="true"
        aria-label="Agent audit log"
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="toolsmodal__head">
          <span className="modal__title">
            <ShieldCheck size={16} aria-hidden />
            Agent audit log
          </span>
          <button className="btn" disabled={streaming || loading || !entries.length || confirming}
            onClick={() => setConfirming(true)}>Clear history…</button>
          <button disabled={loading || confirming} className="icon-btn" title="Refresh" aria-label="Refresh" onClick={() => void reload()}>
            <RefreshCw size={14} aria-hidden focusable={false} />
          </button>
          <button ref={closeRef} className="icon-btn" title="Close" aria-label="Close" onClick={close}>
            <X size={15} aria-hidden focusable={false} />
          </button>
        </div>
        <div className="toolsmodal__body">
          {confirming && (
            <div className="audit__confirm">
              <p>Clear all saved Agent actions on this computer for this account? This includes older entries and other folders.</p>
              <div className="modal__actions">
                <button className="btn" onClick={() => setConfirming(false)}>Cancel</button>
                <button className="btn btn--danger" disabled={loading || streaming} onClick={() => {
                  setConfirming(false);
                  void clear();
                }}>Clear all actions</button>
              </div>
            </div>
          )}
          {loading ? (
            <div className="audit__empty" role="status">Loading…</div>
          ) : error ? (
            <p role="alert">{error}</p>
          ) : entries.length === 0 ? (
            <div className="audit__empty" role="status">No agent actions recorded yet.</div>
          ) : (
            <table className="toolsmodal__table audit__table">
              <thead>
                <tr>
                  <th>When</th>
                  <th>Tool</th>
                  <th>Target</th>
                  <th>Decision</th>
                  <th>Result</th>
                </tr>
              </thead>
              <tbody>
                {entries.map((e, i) => (
                  <tr key={i}>
                    <td className="audit__time"><AuditTime value={e.time} /></td>
                    <td className="audit__tool">{e.tool}</td>
                    <td className="audit__summary" title={e.summary}>
                      <AuditTarget summary={e.summary} />
                    </td>
                    <td>
                      <span className={decisionClass(e.decision)}>{e.decision}</span>
                    </td>
                    <td className={e.status.startsWith("error") ? "audit__err" : ""} title={e.detail}>
                      {e.status === "ok" ? (
                        <span className="audit__result"><Check size={13} aria-hidden /> OK</span>
                      ) : e.status.replaceAll("_", " ")}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
        <p className="audit__foot">
          Latest 500 actions across all workspaces. Folder IDs identify workspaces without storing their full paths.
          Automatic reads run without a separate approval.
        </p>
      </div>
    </div>
  );
}
