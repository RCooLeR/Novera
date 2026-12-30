import { useEffect, useRef, useState } from "react";
import { useStore } from "../../state/store";
import { errMessage, Shell } from "../../api/services";
import { buildIdentityText, type BuildIdentity } from "./aboutBuildIdentity";
import { loadThirdPartyNotices } from "./loadThirdPartyNotices";
import { useDialogFocus } from "../../hooks/useDialogFocus";

const REPO_URL = "https://github.com/RCooLeR/Novera";

// Help → About Novera. Build identity is read from the running executable, not
// duplicated from package metadata that may describe a different artifact.
export default function AboutModal() {
  const open = useStore((s) => s.aboutOpen);
  const close = useStore((s) => s.closeAbout);
  const [build, setBuild] = useState<BuildIdentity | null>(null);
  const [error, setError] = useState("");
  const [buildFailed, setBuildFailed] = useState(false);
  const [showNotices, setShowNotices] = useState(false);
  const [notices, setNotices] = useState<string | null>(null);
  const [noticesError, setNoticesError] = useState(false);
  const noticesHeading = useRef<HTMLHeadingElement>(null);
  const noticesButton = useRef<HTMLButtonElement>(null);
  const noticesWereOpen = useRef(false);
  const closeRef = useRef<HTMLButtonElement | null>(null);
  const dialogRef = useDialogFocus(open, close, closeRef);

  useEffect(() => {
    if (!open) return;
    let current = true;
    setBuild(null);
    setError("");
    setBuildFailed(false);
    void Shell.BuildInfo()
      .then((info) => {
        if (current) setBuild(info);
      })
      .catch((cause: unknown) => {
        if (current) {
          setBuildFailed(true);
          setError(`Build metadata unavailable: ${errMessage(cause)}`);
        }
      });
    return () => {
      current = false;
    };
  }, [open]);

  useEffect(() => {
    if (!open) { noticesWereOpen.current = false; setShowNotices(false); return; }
    if (!showNotices) {
      if (noticesWereOpen.current) noticesButton.current?.focus();
      noticesWereOpen.current = false;
      return;
    }
    noticesWereOpen.current = true;
    noticesHeading.current?.focus();
    const controller = new AbortController();
    setNoticesError(false);
    setNotices(null);
    void loadThirdPartyNotices(controller.signal).then((text) => {
      if (!controller.signal.aborted) setNotices(text);
    }).catch(() => {
      if (!controller.signal.aborted) setNoticesError(true);
    });
    return () => controller.abort();
  }, [open, showNotices]);

  if (!open) return null;

  const openDocumentation = async (page = "#readme") => {
    setError("");
    try {
      await Shell.OpenExternal(`${REPO_URL}${page}`);
    } catch (cause) {
      setError(`Could not open documentation: ${errMessage(cause)}`);
    }
  };

  return (
    <div className="modal-overlay" onClick={close}>
      <div
        ref={dialogRef}
        className={`modal about${showNotices ? " about--notices" : ""}`}
        role="dialog"
        aria-modal="true"
        aria-label={showNotices ? "Third-party notices" : "About Novera"}
        onClick={(event) => event.stopPropagation()}
      >
        {showNotices ? <section aria-label="Bundled dependency notices">
          <h2 ref={noticesHeading} tabIndex={-1}>Third-party notices</h2>
          <p className="about__meta">Bundled license texts, component versions and source locations. Available offline in this application.</p>
          {noticesError ? <p role="alert">Could not load bundled notices. Go back and reopen this view to retry.</p>
            : notices === null ? <p role="status">Loading bundled notices…</p>
              : <pre className="about__notices" tabIndex={0} aria-label="Third-party license and notice texts">{notices}</pre>}
        </section> : <>
        <div className="about__head">
          <img className="about__logo" src="/novera-logo.png" alt="" />
          <div>
            <div className="about__name">Novera</div>
            <div className="about__tag">Local-first AI workbench</div>
          </div>
        </div>
        <p className="about__text">
          Code, data files, SQL dumps, databases, terminals, and local or OpenAI-compatible LLMs in one desktop app. A
          bounded, windowed engine handles large files without sending whole-file content across the Go/JavaScript
          bridge, with line numbers, in-file search, hex view, follow-tail, syntax highlighting, guarded editing, and
          CSV/SQL tools. Actual limits depend on file structure, operation, storage, memory, and available disk space.
        </p>
        <p className="about__meta">
          Review AI suggestions before using them. Your model provider receives prompts, attachments and Agent tool results.
          Check release notes for updates. This build has no automatic updater.
        </p>
        <p className="about__meta">{build ? buildIdentityText(build) : buildFailed ? "Build identity unavailable" : "Loading build identity…"}</p>
        {build && (
          <p className="about__meta">
            {build.goVersion} · Wails {build.wailsVersion} · React + TypeScript
          </p>
        )}
        {error && (
          <div className="alert alert--error" role="alert">
            {error}
          </div>
        )}
        </>}
        <div className="modal__actions">
          {showNotices ? <button className="btn" onClick={() => setShowNotices(false)}>Back to About</button>
            : <button ref={noticesButton} className="btn" onClick={() => setShowNotices(true)}>Third-party notices</button>}
          {!showNotices && <>
          <button className="btn" onClick={() => void openDocumentation("/releases")}>Releases</button>
          <button className="btn" onClick={() => void openDocumentation("/security/advisories/new")}>Report privately</button>
          <button className="btn" onClick={() => void openDocumentation()}>
            Documentation
          </button>
          </>}
          <button ref={closeRef} className="btn btn--primary" onClick={close}>
            Close
          </button>
        </div>
      </div>
    </div>
  );
}
