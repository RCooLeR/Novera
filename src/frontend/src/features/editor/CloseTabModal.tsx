import { useRef } from "react";
import { useStore } from "../../state/store";
import { useDialogFocus } from "../../hooks/useDialogFocus";

// Shown when closing an editor tab with unsaved edits. Large-file staging can
// only be saved as a new copy from its editor; this dialog permits an explicit
// discard but never offers direct source replacement.
export default function CloseTabModal() {
  const path = useStore((state) => state.pendingTabClose);
  const saving = useStore((state) => state.pendingTabCloseSaving);
  const error = useStore((state) => state.pendingTabCloseError);
  const setActive = useStore((state) => state.setActive);
  const tab = useStore((state) => state.tabs.find((item) => item.path === state.pendingTabClose) ?? null);
  const confirmCloseTab = useStore((state) => state.confirmCloseTab);
  const cancelCloseTab = useStore((state) => state.cancelCloseTab);
  const cancelRef = useRef<HTMLButtonElement | null>(null);
  const dialogRef = useDialogFocus(!!path, cancelCloseTab, cancelRef);
  const largeFileDirty = !!tab?.largeFileDirty;

  if (!path) return null;

  return (
    <div className="modal-overlay" onMouseDown={cancelCloseTab}>
      <div
        ref={dialogRef}
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-label="Unsaved changes"
        aria-busy={saving}
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="modal__title">Unsaved changes</div>
        <div className="modal__text">
          <code>{tab?.recovery ? tab.name : path}</code>{" "}
          {largeFileDirty ? "has staged edits. Save a copy in the editor or discard the edits permanently."
            : tab?.recovery ? "is an unsaved recovery draft. Use Save As in the editor to keep it."
            : tab?.staleOnDisk ? "changed on disk. Review the file in the editor before saving."
            : "has unsaved changes. Your changes will be lost if you don’t save them."}
        </div>
        {error && <div className="modal__error" role="alert">{error}</div>}
        <div className="modal__actions">
          <button ref={cancelRef} className="btn" disabled={saving} onClick={cancelCloseTab}>
            Cancel
          </button>
          <button className={largeFileDirty ? "btn btn--danger" : "btn"} disabled={saving} onClick={() => void confirmCloseTab(false)}>
            {largeFileDirty ? (saving ? "Discarding…" : "Discard & Close") : "Don't Save"}
          </button>
          {!largeFileDirty && (tab?.staleOnDisk || tab?.recovery ? (
            <button className="btn btn--primary" disabled={saving} onClick={() => {
              cancelCloseTab();
              setActive(path);
            }}>
              Review File
            </button>
          ) : (
            <button className="btn btn--primary" disabled={saving} onClick={() => void confirmCloseTab(true)}>
              {saving ? "Saving…" : "Save & Close"}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
