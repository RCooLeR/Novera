import { useRef, type ReactNode } from "react";
import { useDialogFocus } from "../../hooks/useDialogFocus";

// A small accessible confirmation dialog: role=dialog + aria-modal, autofocuses
// Cancel for destructive actions, closes on Escape, traps Tab, and cancels on
// backdrop click. Shared by destructive confirmations across the app.
export default function ConfirmModal({
  title,
  body,
  confirmLabel = "OK",
  cancelLabel = "Cancel",
  danger = false,
  confirmDisabled = false,
  fallbackFocus,
  onConfirm,
  onCancel,
}: {
  title: string;
  body?: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  confirmDisabled?: boolean;
  fallbackFocus?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const confirmRef = useRef<HTMLButtonElement | null>(null);
  const cancelRef = useRef<HTMLButtonElement | null>(null);
  const dialogRef = useDialogFocus(true, onCancel, danger ? cancelRef : confirmRef, fallbackFocus);

  return (
    <div className="modal-overlay" onMouseDown={onCancel}>
      <div
        ref={dialogRef}
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="modal__title">{title}</div>
        {body != null && <div className="modal__text">{body}</div>}
        <div className="modal__actions">
          <button ref={cancelRef} className="btn" onClick={onCancel}>
            {cancelLabel}
          </button>
          <button ref={confirmRef} disabled={confirmDisabled} className={`btn ${danger ? "btn--danger" : "btn--primary"}`} onClick={onConfirm}>
            {confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
