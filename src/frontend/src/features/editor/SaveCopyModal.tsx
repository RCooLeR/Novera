import { useEffect, useRef, useState, type FormEvent } from "react";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import { displayPath } from "../../lib/workspace/displayPath";
import { validateSaveCopyPath } from "../../state/slices/saveSlice";
import { useStore } from "../../state/store";

function suggestedPath(path: string, mode: "as" | "copy", recovered = false): string {
  const nameStart = path.lastIndexOf("/") + 1;
  const extension = path.lastIndexOf(".");
  const suffix = recovered ? "-recovered" : mode === "as" ? "-saved" : "-copy";
  return extension > nameStart ? `${path.slice(0, extension)}${suffix}${path.slice(extension)}` : `${path}${suffix}`;
}

export default function SaveCopyModal() {
  const request = useStore((state) => state.pendingSaveCopy);
  const busy = useStore((state) => state.saveCopyBusy);
  const root = useStore((state) => state.root);
  const workspaceInstanceId = useStore((state) => state.workspaceInstanceId);
  const cancel = useStore((state) => state.cancelSaveCopy);
  const save = useStore((state) => state.saveCopyTo);
  const [path, setPath] = useState("");
  const [writeError, setWriteError] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const visible = request !== null && request.workspaceInstanceId === workspaceInstanceId;
  const dialog = useDialogFocus(visible, cancel, input);

  useEffect(() => {
    if (!request) return;
    setPath(suggestedPath(request.tab.recovery?.originalPath ?? request.tab.path, request.mode, Boolean(request.tab.recovery)));
    setWriteError("");
  }, [request]);

  if (!visible) return null;
  const validation = validateSaveCopyPath(path);
  const error = writeError || validation;
  const title = request.mode === "as" ? "Save As" : "Save Copy";

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (busy || validation) return;
    const error = await save(path);
    const state = useStore.getState();
    if (state.pendingSaveCopy !== request) {
      if (error && state.workspaceInstanceId === workspaceInstanceId) state.setStatus(error, "error");
      return;
    }
    if (error) setWriteError(error);
    else useStore.getState().cancelSaveCopy();
  };

  return (
    <div className="modal-overlay" onMouseDown={cancel}>
      <div ref={dialog} className="modal save-copy-modal" role="dialog" aria-modal="true" aria-label={title} onMouseDown={(event) => event.stopPropagation()}>
        <div className="modal__title">{title}</div>
        <div className="modal__text">{request.tab.recovery ? "Recovered from" : "From"} <code><bdi>{displayPath(root, request.tab.recovery?.originalPath ?? request.tab.path)}</bdi></code></div>
        <form onSubmit={(event) => void submit(event)}>
          <label>
            Destination in workspace
            <input
              ref={input}
              className="modal__input"
              value={path}
              disabled={busy}
              spellCheck={false}
              aria-invalid={Boolean(error)}
              aria-describedby={error ? "save-copy-error" : "save-copy-destination"}
              onChange={(event) => {
                setPath(event.target.value);
                setWriteError("");
              }}
            />
          </label>
          {error ? <div id="save-copy-error" className="modal__error" role="alert">{error}</div>
            : <div id="save-copy-destination" className="modal__text"><code><bdi>{displayPath(root, path)}</bdi></code></div>}
          <div className="modal__actions">
            <button type="button" className="btn" onClick={cancel}>{busy ? "Continue in background" : "Cancel"}</button>
            <button type="submit" className="btn btn--primary" disabled={busy || Boolean(validation)}>{busy ? "Saving…" : title}</button>
          </div>
        </form>
      </div>
    </div>
  );
}
