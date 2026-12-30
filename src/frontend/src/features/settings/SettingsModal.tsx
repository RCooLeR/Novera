import { useCallback, useRef, useState } from "react";
import { X } from "lucide-react";
import ConfirmModal from "../../components/ConfirmModal";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import { useStore } from "../../state/store";
import SettingsView from "./SettingsView";
import "./settings.css";

export default function SettingsModal() {
  const open = useStore((s) => s.settingsOpen);
  const close = useStore((s) => s.closeSettings);
  const saving = useStore((s) => s.llmConfigSaving);
  const closeRef = useRef<HTMLButtonElement>(null);
  const dirtyDraft = useRef(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const noteDraft = useCallback((dirty: boolean) => { dirtyDraft.current = dirty; }, []);
  const requestClose = () => {
    if (useStore.getState().llmConfigSaving) return;
    if (document.activeElement instanceof HTMLInputElement && document.activeElement.type === "number") document.activeElement.blur();
    if (dirtyDraft.current) setConfirmDiscard(true);
    else close();
  };
  const dialogRef = useDialogFocus(open, requestClose, closeRef);
  if (!open) return null;

  return (
    <div className="modal-overlay" onMouseDown={requestClose}>
      <div
        ref={dialogRef}
        className="modal settings-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="settings-title"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <header>
          <h2 id="settings-title">Settings</h2>
          <button ref={closeRef} className="icon-btn" aria-label="Close settings" disabled={saving} onClick={requestClose}>
            <X size={18} aria-hidden="true" />
          </button>
        </header>
        <SettingsView onProviderDraftChange={noteDraft} />
        {confirmDiscard && (
          <ConfirmModal
            title="Discard unsaved AI settings?"
            body="Closing Settings will discard the provider draft and any unsaved API key entry."
            confirmLabel="Discard changes"
            danger
            onCancel={() => setConfirmDiscard(false)}
            onConfirm={() => {
              if (useStore.getState().llmConfigSaving) return;
              setConfirmDiscard(false);
              close();
            }}
          />
        )}
      </div>
    </div>
  );
}
