import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ChevronDown, CircleAlert, X } from "lucide-react";
import { Breadcrumb } from "../features/editor";
import { nextLinearIndex, type LinearNavigationKey } from "../lib/ui/keyboardNavigation";
import { lineEnding } from "../lib/workspace/lineEndings";
import { encodingChoices, encodingLabel, unknownEncoding } from "../lib/workspace/encodingChoices";
import { useStore } from "../state/store";

const LANGUAGE_LABELS: Record<string, string> = {
  css: "CSS", go: "Go", html: "HTML", javascript: "JavaScript", json: "JSON", plaintext: "Plain text",
  sql: "SQL", typescript: "TypeScript", xml: "XML", yaml: "YAML",
};

// Also used outside the dock while the workspace is hidden.
export function StatusNotice() {
  const status = useStore((s) => s.status);
  const dismissStatus = useStore((s) => s.dismissStatus);
  if (!status) return null;

  const style = status.kind === "error"
    ? { background: "var(--red-bg)", color: "var(--red)" }
    : status.kind === "success" ? { background: "var(--green-bg)", color: "var(--green-text)" } : undefined;

  return (
    <div className="statusbar statusbar--notice" style={style}>
      <span className="statusbar__message" role={status.kind === "error" ? "alert" : "status"}>
        {status.message}
      </span>
      {status.kind === "error" && (
        <button type="button" className="statusbar__btn" title="Dismiss status" aria-label="Dismiss status" onClick={dismissStatus}>
          <X size={12} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

export default function StatusBar() {
  const hasStatus = useStore((s) => Boolean(s.status));
  if (hasStatus) return <StatusNotice />;
  return <div className="statusbar idle">No folder open</div>;
}

export function WorkspaceFooter({ visible }: { visible: boolean }) {
  const tab = useStore((s) => s.tabs.find((t) => t.path === s.activePath) ?? null);
  const diagnostics = useStore((s) => s.diagnostics);
  const showProblems = useStore((s) => s.showProblems);
  const reopenWithEncoding = useStore((s) => s.reopenWithEncoding);
  const convertEncoding = useStore((s) => s.convertEncoding);
  const [encMenu, setEncMenu] = useState(false);
  const encTriggerRef = useRef<HTMLButtonElement | null>(null);
  const encItemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const editable = !!tab && tab.kind === "file" && !tab.recovery && !tab.binary && !tab.tooLarge;
  const text = editable ? tab.content : undefined;
  const eol = useMemo(() => text === undefined ? null : lineEnding(text), [text]);
  const enc = tab?.encoding || "utf-8";
  const choices = useMemo(() => encodingChoices(enc), [enc]);
  const nonUtf8 = enc !== "utf-8";

  const errors = diagnostics?.items.filter((d) => d.severity === "error").length ?? 0;
  const warnings = diagnostics?.items.filter((d) => d.severity !== "error").length ?? 0;

  useLayoutEffect(() => { setEncMenu(false); }, [tab?.instanceId, visible]);

  useEffect(() => {
    if (!encMenu) return;
    const current = Math.max(0, choices.findIndex((item) => item.id === enc));
    encItemRefs.current[current]?.focus();
  }, [choices, enc, encMenu]);

  const closeEncodingMenu = (restoreFocus = false) => {
    setEncMenu(false);
    if (restoreFocus) requestAnimationFrame(() => encTriggerRef.current?.focus());
  };

  const navigateEncodingMenu = (index: number, key: LinearNavigationKey) => {
    const next = nextLinearIndex(index, choices.length, key);
    encItemRefs.current[next]?.focus();
  };

  if (!tab && errors + warnings === 0) return null;

  return (
    <footer className="workspace-dock__footer">
      <div className="workspace-dock__path"><Breadcrumb /></div>
      {errors + warnings > 0 && (
        <button type="button" className="statusbar__item statusbar__btn" onClick={showProblems} title="Show Problems" aria-label={`Show Problems (${errors} errors, ${warnings} warnings)`}>
          {errors > 0 && <><CircleAlert size={12} aria-hidden="true" /> {errors}</>}
          {warnings > 0 && <><AlertTriangle size={12} aria-hidden="true" /> {warnings}</>}
        </button>
      )}
      {tab?.language && <span className="workspace-dock__language">{LANGUAGE_LABELS[tab.language] ?? tab.language}</span>}
      {eol && <span className="workspace-dock__eol" title={`Buffer line endings: ${eol}`}>{eol}</span>}
      {tab?.recovery && <span className="statusbar__item">{encodingLabel(enc)}</span>}
      {editable && !tab.recovery && (
        <span className="statusbar__encwrap">
          <button
            ref={encTriggerRef}
            type="button"
            className="statusbar__item statusbar__btn"
            style={nonUtf8 ? { color: "var(--amber)", fontWeight: 600 } : undefined}
            title={enc === unknownEncoding
              ? "Check the source encoding before converting. Reopening leaves the file unchanged."
              : "File encoding options"}
            aria-haspopup="menu"
            aria-expanded={visible && encMenu}
            onClick={() => setEncMenu((o) => !o)}
          >
            {nonUtf8 && <AlertTriangle size={12} aria-hidden="true" />}
            {encodingLabel(enc)}
            <ChevronDown size={11} aria-hidden="true" />
          </button>
          {visible && encMenu && (
            <>
              <div className="statusbar__encbackdrop" aria-hidden="true" onClick={() => closeEncodingMenu()} />
              <div
                className="statusbar__encmenu"
                role="menu"
                aria-label="File encoding"
                onKeyDown={(event) => {
                  if (event.key === "Escape" || event.key === "Tab") {
                    if (event.key === "Escape") event.preventDefault();
                    closeEncodingMenu(event.key === "Escape");
                  }
                }}
              >
                <div className="statusbar__encmenu-title" aria-hidden="true">
                  {enc === unknownEncoding ? "Choose source encoding" : "File encoding"}
                </div>
                {choices.map((e, index) => (
                  <button
                    type="button"
                    ref={(element) => {
                      encItemRefs.current[index] = element;
                    }}
                    key={e.id}
                    className={`statusbar__encmenu-item ${e.id === enc ? "active" : ""}`}
                    role="menuitemradio"
                    aria-checked={e.id === enc}
                    onKeyDown={(event) => {
                      if (["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) {
                        event.preventDefault();
                        navigateEncodingMenu(index, event.key as LinearNavigationKey);
                      }
                    }}
                    onClick={() => {
                      closeEncodingMenu(true);
                      if (e.id === enc) return;
                      if (e.reopen) void reopenWithEncoding(tab.path, e.id);
                      else void convertEncoding(tab.path, e.id);
                    }}
                  >
                    {e.reopen ? "Reopen as " : "Save as "}{e.label}
                    {e.id === enc ? " ✓" : ""}
                  </button>
                ))}
              </div>
            </>
          )}
        </span>
      )}
    </footer>
  );
}
