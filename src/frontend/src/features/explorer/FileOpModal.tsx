import { useEffect, useRef, useState } from "react";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import { displayPath } from "../../lib/workspace/displayPath";
import { useStore } from "../../state/store";
import { validateFileName } from "../../lib/workspace/validate";

export default function FileOpModal() {
  const op = useStore((s) => s.pendingFileOp);
  const busy = useStore((s) => s.pendingFileOp !== null && s.pendingFileOp === s.submittingFileOp);
  const failure = useStore((s) => s.fileOpError?.op === s.pendingFileOp ? s.fileOpError.message : null);
  const root = useStore((s) => s.root);
  const submit = useStore((s) => s.submitFileOp);
  const cancel = useStore((s) => s.cancelFileOp);
  const [value, setValue] = useState("");
  const [submittedValue, setSubmittedValue] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const dialogRef = useDialogFocus(!!op, cancel, inputRef, '.sidebar [role="tree"]');
  const validation = value ? validateFileName(value) : "";
  const error = validation || (submittedValue === value ? failure : null);
  const canSubmit = !!value && !validation && !busy;
  const send = () => {
    setSubmittedValue(value);
    void submit(value);
  };

  useEffect(() => {
    if (op) {
      setValue(op.initial);
      setSubmittedValue(null);
      const frame = requestAnimationFrame(() => {
        const dot = op.initial.lastIndexOf(".");
        inputRef.current?.setSelectionRange(0, dot > 0 ? dot : op.initial.length);
      });
      return () => cancelAnimationFrame(frame);
    }
  }, [op]);

  if (!op) return null;

  return (
    <div className="modal-overlay" onMouseDown={cancel}>
      <div
        ref={dialogRef}
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-label={op.title}
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="modal__title">{op.title}</div>
        <div className="modal__text" id="file-op-location">
          {op.type === "rename" ? "From" : "In"} <code><bdi>{displayPath(root, op.targetRel)}</bdi></code>
        </div>
        <input
          ref={inputRef}
          className="modal__input"
          value={value}
          disabled={busy}
          spellCheck={false}
          aria-label={op.type === "rename" ? "New name" : op.type === "newFolder" ? "Folder name" : "File name"}
          aria-describedby={error ? "file-op-location file-op-error" : "file-op-location"}
          aria-invalid={!!error}
          placeholder={op.type === "newFolder" ? "folder name" : "file name"}
          onChange={(e) => setValue(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing) {
              e.preventDefault();
              if (canSubmit) send();
            }
          }}
        />
        {error && <div className="modal__error" id="file-op-error" role="alert">{error}</div>}
        <div className="modal__actions">
          <button className="btn" disabled={busy} onClick={cancel}>
            Cancel
          </button>
          <button className="btn btn--primary" onClick={send} disabled={!canSubmit}>
            {busy ? "Working…" : op.type === "rename" ? "Rename" : "Create"}
          </button>
        </div>
      </div>
    </div>
  );
}
