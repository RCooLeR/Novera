import { useRef } from "react";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import { useStore } from "../../state/store";

const keepOpen = () => {};

export default function DraftRecoveryModal() {
  const drafts = useStore((state) => state.draftRecoveryPending);
  const busy = useStore((state) => state.draftRecoveryWorking);
  const error = useStore((state) => state.draftRecoveryError);
  const restore = useStore((state) => state.restoreDraftRecovery);
  const discard = useStore((state) => state.discardDraftRecovery);
  const primary = useRef<HTMLButtonElement>(null);
  const dialog = useDialogFocus(drafts.length > 0, keepOpen, primary);

  if (drafts.length === 0) return null;
  return (
    <div className="modal-overlay">
      <div ref={dialog} className="modal draft-recovery-modal" role="dialog" aria-modal="true" aria-labelledby="recover-draft-heading">
        <div className="modal__title" id="recover-draft-heading">Recover unsaved drafts?</div>
        <div className="modal__text">Novera kept these drafts in memory when the editor reloaded. Recover opens editable copies. Use Save As to write a new file.</div>
        <ul className="modal__text draft-recovery-modal__paths">
          {drafts.map((draft, index) => <li key={`${draft.path}:${index}`}><bdi>{draft.path}</bdi></li>)}
        </ul>
        {error && <div className="modal__error" role="alert">{error}</div>}
        <div className="modal__actions">
          <button type="button" className="btn btn--danger" disabled={busy} onClick={() => void discard()}>Discard drafts</button>
          <button type="button" ref={primary} className="btn btn--primary" disabled={busy} onClick={restore}>Recover drafts</button>
        </div>
      </div>
    </div>
  );
}
