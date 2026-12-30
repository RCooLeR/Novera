import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Square, Wrench, X } from "lucide-react";
import { useStore, type ChatMsg } from "../../state/store";
import { approvalIntentPages, approvalReview, visibleApprovalText } from "./approvalIntent";
import { toolCardPresentation } from "./toolCardPresentation";

const registryTools = new Set([
  "create_artifact", "csv_to_sql", "extract_dump_table", "dump_table_to_csv",
  "clean_sql_dump", "csv_select_columns", "csv_add_column", "split_dump",
]);

const outcomeLabels = {
  success: "Completed", error: "Failed", denied: "Denied", timed_out: "Timed out",
  canceled: "Canceled", stale: "Changed since review", skipped: "Skipped",
};

function ToolResult({ msg }: { msg: ChatMsg }) {
  if (msg.result === undefined && !msg.outcome) return null;
  const label = msg.stoppedMayHaveCompleted ? "Stopped, may have completed" : msg.outcome ? outcomeLabels[msg.outcome] : "Result";
  return (
    <details className="toolcard__status" data-outcome={msg.outcome}>
      <summary>{label}</summary>
      <pre className="toolcard__detail">{visibleApprovalText(msg.result || "No output")}</pre>
    </details>
  );
}

function IntentPage({ text, onReached }: { text: string; onReached: () => void }) {
  const end = useRef<HTMLSpanElement | null>(null);
  useEffect(() => {
    if (!end.current || typeof IntersectionObserver !== "function") return;
    // Observe the final line against the viewport and every clipping ancestor,
    // including this page's own scroll box. Selecting a page alone is not review.
    let active = true;
    const observer = new IntersectionObserver((entries) => {
      if (active && entries.some((entry) => entry.isIntersecting && entry.intersectionRatio === 1)) onReached();
    }, { threshold: 1 });
    observer.observe(end.current);
    return () => { active = false; observer.disconnect(); };
  }, [onReached]);
  return <pre className="toolcard__detail" aria-label="Full approval request" tabIndex={0}>
    {visibleApprovalText(text)}<span ref={end} className="toolcard__intentend" aria-hidden="true" />
  </pre>;
}

function Approval({ msg }: { msg: ChatMsg }) {
  const approve = useStore((s) => s.approveAgent);
  const review = useMemo(() => approvalReview(msg), [msg]);
  const pages = useMemo(() => approvalIntentPages(msg.intent ?? ""), [msg.intent]);
  const [page, setPage] = useState(0);
  const [ready, setReady] = useState(false);
  const [pageReached, setPageReached] = useState(false);
  const reachedEnd = useCallback(() => setPageReached(true), []);
  const decided = useRef(false);
  const [secondsLeft, setSecondsLeft] = useState<number | null>(null);
  const [verified, setVerified] = useState<boolean | null>(null);
  const presentation = toolCardPresentation(msg.tool ?? "", review?.args);
  useEffect(() => {
    if (!review || !msg.intent) return;
    let active = true;
    const verify = async () => {
      const bytes = new TextEncoder().encode(msg.intent);
      const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
      const actual = Array.from(hash, (value) => value.toString(16).padStart(2, "0")).join("");
      if (active) setVerified(actual === msg.intentDigest);
    };
    void verify().catch(() => { if (active) setVerified(false); });
    const updateCountdown = () => setSecondsLeft(Math.max(0, Math.ceil((review.expiresAt - Date.now()) / 1000)));
    updateCountdown();
    const timer = window.setInterval(updateCountdown, 1000);
    return () => { active = false; window.clearInterval(timer); };
  }, [review, msg.intent, msg.intentDigest]);
  useEffect(() => {
    // A second click from a previous card or the last Next button must not grant consent.
    const timer = window.setTimeout(() => setReady(true), 600);
    return () => window.clearTimeout(timer);
  }, [page]);
  const changePage = (next: number) => {
    setReady(false);
    setPageReached(false);
    setPage(next);
  };
  const invalid = !review || !presentation.approvalSafe || verified === false;
  const expired = secondsLeft === 0;
  const allow = !invalid && verified && ready && pageReached && !expired && page === pages.length - 1;
  return (
    <div className="toolcard__approve">
      <span>{visibleApprovalText(presentation.prompt)}</span>
      {presentation.detail && <pre className="toolcard__detail toolcard__actiondetail">{visibleApprovalText(presentation.detail)}</pre>}
      {msg.tool && registryTools.has(msg.tool) && (
        <div className="toolcard__detail">
          Records output paths in <code>.novera/artifacts.json</code>. This workspace file may appear in source control.
        </div>
      )}
      {review?.fields.map(({ label, value }, index) => (
        <div key={index} className="toolcard__field">
          <strong>{visibleApprovalText(label)}</strong>
          <pre className="toolcard__detail">{visibleApprovalText(value) || "(empty)"}</pre>
        </div>
      ))}
      {invalid && <div role="alert" className="toolcard__intenterror">Could not verify this request. Deny it and request a new review.</div>}
      {expired && <div role="status">This approval expired.</div>}
      <div className="toolcard__intent">
        <div className="toolcard__intentmeta">
          <span>Full request · page {page + 1} of {pages.length}</span>
          {secondsLeft !== null && secondsLeft > 0 && (
            <span title={review ? `Expires ${new Date(review.expiresAt).toLocaleTimeString()}` : undefined}>
              {Math.floor(secondsLeft / 60)}:{String(secondsLeft % 60).padStart(2, "0")} remaining
            </span>
          )}
        </div>
        <p>Exact approval JSON: Unicode escapes represent characters shown in the readable fields above.</p>
        <IntentPage key={page} text={pages[page]} onReached={reachedEnd} />
        {!pageReached && <div role="status">
          {typeof IntersectionObserver === "function"
            ? "Scroll to the last line of this page to continue."
            : "This window cannot verify the full request. Deny the request and update your webview."}
        </div>}
        {pages.length > 1 && (
          <div className="toolcard__intentpages">
            <button type="button" className="btn" disabled={page === 0} onClick={() => changePage(page - 1)}>Previous</button>
            <button type="button" className="btn" disabled={page === pages.length - 1 || !pageReached || !ready} onClick={(event) => {
              if (event.detail < 2 && pageReached && ready) changePage(page + 1);
            }}>Next</button>
          </div>
        )}
        <div className="toolcard__digest">SHA-256 <code>{msg.intentDigest}</code></div>
      </div>
      <div className="toolcard__approvebtns">
        <button type="button" className="btn btn--primary" disabled={!allow}
          onClick={(event) => {
            if (event.detail < 2 && allow && !decided.current) {
              decided.current = true;
              void approve(msg.callId!, true, msg.intentDigest);
            }
          }}>
          <Check size={13} /> Allow
        </button>
        <button type="button" className="btn" disabled={expired || !msg.intentDigest} onClick={() => {
          if (!decided.current) {
            decided.current = true;
            void approve(msg.callId!, false, msg.intentDigest);
          }
        }}>
          <X size={13} /> Deny
        </button>
      </div>
    </div>
  );
}

export function ToolCard({ msg }: { msg: ChatMsg }) {
  const pending = msg.approval === "pending";
  const review = useMemo(() => approvalReview(msg), [msg]);
  const tool = msg.tool ?? "tool";
  const { summary } = toolCardPresentation(tool, msg.intent ? review?.args : msg.args);
  return (
    <div className="toolcard" data-pending={pending} tabIndex={-1}>
      <div className="toolcard__head">
        <Wrench size={13} />
        <span className="toolcard__name">{visibleApprovalText(tool)}</span>
        <span className="toolcard__arg">{visibleApprovalText(summary)}</span>
      </div>
      {pending && msg.callId && <Approval key={JSON.stringify([msg.callId, msg.intentDigest, msg.intent, msg.expiresAt])} msg={msg} />}
      <ToolResult msg={msg} />
    </div>
  );
}

export function ContinueCard({ msg }: { msg: ChatMsg }) {
  const approveAgent = useStore((s) => s.approveAgent);
  const steps = msg.content || "";
  if (msg.approval !== "pending" || !msg.callId) {
    return (
      <div className="continuecard continuecard--resolved">
        {msg.approval === "approved" ? `Continued past ${steps} steps.` : `Stopped at ${steps} steps.`}
      </div>
    );
  }
  return (
    <div className="continuecard" data-pending="true" tabIndex={-1}>
      <div className="continuecard__text">
        The agent has run <b>{steps}</b> steps and isn't finished. Keep going?
      </div>
      <div className="continuecard__btns">
        <button className="btn btn--primary" onClick={(event) => { if (event.detail < 2) void approveAgent(msg.callId!, true); }}>
          <Check size={13} /> Continue
        </button>
        <button className="btn" onClick={() => void approveAgent(msg.callId!, false)}>
          <Square size={13} /> Stop
        </button>
      </div>
    </div>
  );
}
