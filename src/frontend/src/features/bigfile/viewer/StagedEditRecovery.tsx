import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { BigFile, errMessage } from "../../../api/services";
import { useDialogFocus } from "../../../hooks/useDialogFocus";
import { writeClipboardText } from "../../../lib/ui/clipboard";
import "./stagedEditRecovery.css";

type Page = Awaited<ReturnType<typeof BigFile.GetStagedEditRecovery>>;
type Position = Pick<Page, "revision" | "index" | "offset">;

export default function StagedEditRecovery({ fileId, revision = "" }: { fileId: string; revision?: string }) {
  const [openFor, setOpenFor] = useState<string | null>(null);
  return (
    <>
      <button type="button" className="btn" aria-haspopup="dialog" onClick={() => setOpenFor(fileId)}>
        Recover staged edits…
      </button>
      {openFor === fileId && createPortal(
        <RecoveryDialog fileId={fileId} revision={revision} close={() => setOpenFor(null)} />,
        document.body,
      )}
    </>
  );
}

function RecoveryDialog({ fileId, revision, close }: { fileId: string; revision: string; close: () => void }) {
  const dialogRef = useDialogFocus(true, close);
  const [position, setPosition] = useState<Position>({ revision, index: 0, offset: 0 });
  const [previous, setPrevious] = useState<Position[]>([]);
  const [page, setPage] = useState<Page | null>(null);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState("");
  const [copying, setCopying] = useState(false);

  useEffect(() => {
    let active = true;
    void BigFile.GetStagedEditRecovery(fileId, position.revision, position.index, position.offset).then(
      (result) => { if (active) setPage(result); },
      (reason) => { if (active) setError(errMessage(reason)); },
    );
    return () => { active = false; };
  }, [fileId, position]);

  const moreText = page && page.nextOffset < page.totalBytes;
  const partial = page && (page.offset > 0 || moreText);
  function navigate(back: boolean) {
    if (!page) return;
    // Remember only byte positions. Even the first page must be pinned to
    // the same revision on the way back, including after a discard/reopen.
    const { revision, index, offset } = page;
    if (back) {
      setPosition(previous[previous.length - 1]);
      setPrevious(previous.slice(0, -1));
    } else {
      setPrevious([...previous, { revision, index, offset }]);
      setPosition({ revision, index: moreText ? index : index + 1, offset: moreText ? page.nextOffset : 0 });
    }
    setError("");
    setCopied("");
    setPage(null);
  }

  async function copy(withOffsets: boolean) {
    if (!page) return;
    setCopied("");
    setError("");
    setCopying(true);
    try {
      const { sourceStart, sourceEnd, offset, nextOffset, totalBytes, text } = page;
      await writeClipboardText(withOffsets
        ? JSON.stringify({ sourceStart, sourceEnd, offset, nextOffset, totalBytes, text })
        : text);
      setCopied(withOffsets ? "Copied this page with offsets as JSON." : partial ? "Copied this part." : "Copied staged text.");
    } catch (reason) {
      setError(errMessage(reason));
    } finally {
      setCopying(false);
    }
  }

  return (
    <div className="modal-overlay" onMouseDown={close}>
      <div ref={dialogRef} role="dialog" aria-modal="true" aria-label="Recover staged edits"
        className="modal staged-recovery" onMouseDown={(event) => event.stopPropagation()}>
        <div className="modal__title">Recover staged edits</div>
        <div className="modal__text">
          Only staged changes appear here. Copy any draft separately from the editor.
          Byte ranges refer to the original file and exclude the end offset.
        </div>
        {page ? (
          <>
            <div className="modal__text" role="status">
              Change {page.index + 1} of {page.count} · {page.totalBytes === 0 ? "Delete" : page.sourceStart === page.sourceEnd ? "Insert at" : "Replace"}{" "}
              <code>[{page.sourceStart}, {page.sourceEnd})</code>
              {partial && <div>Copy each part in order. Showing bytes [{page.offset}, {page.nextOffset}) of {page.totalBytes}.</div>}
            </div>
            {page.totalBytes > 0 && (
              <textarea className="modal__input" readOnly spellCheck={false} rows={8}
                aria-label="Staged replacement text" value={page.text} />
            )}
          </>
        ) : !error && <div className="modal__text" role="status">Loading staged changes…</div>}
        {error && <div className="modal__error" role="alert">{error}</div>}
        {copied && <div className="modal__text" role="status">{copied}</div>}
        <div className="modal__actions">
          <button type="button" className="btn" onClick={close}>Close</button>
          {page && (
            <>
              <button type="button" className="btn" disabled={copying || !previous.length}
                onClick={() => navigate(true)}>Previous</button>
              <button type="button" className="btn" disabled={copying || (!moreText && page.index + 1 === page.count)}
                onClick={() => navigate(false)}>{moreText ? "Next part" : "Next change"}</button>
              <button type="button" className="btn" disabled={copying} onClick={() => void copy(true)}>
                Copy with offsets
              </button>
              {page.totalBytes > 0 && (
                <button type="button" className="btn btn--primary" disabled={copying} onClick={() => void copy(false)}>
                  {partial ? "Copy this part" : "Copy staged text"}
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
