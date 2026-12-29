import { useState } from "react";

interface LargeFileSaveActionsProps {
  saving: boolean;
  stale?: boolean;
  hasEdits: boolean;
  discardDanger?: boolean;
  onSaveCopy: () => void;
  onDiscard: () => void;
}

/**
 * The supported large-file edit settlement actions.
 *
 * Direct source replacement is intentionally absent until its recovery and
 * lifecycle guarantees are strong enough to expose as a product feature.
 */
export default function LargeFileSaveActions({
  saving,
  stale = false,
  hasEdits,
  discardDanger = false,
  onSaveCopy,
  onDiscard,
}: LargeFileSaveActionsProps) {
  const disabled = saving || !hasEdits;
  const [confirm, setConfirm] = useState(false);
  if (confirm && !disabled) {
    return (
      <>
        <span role="alert">Discard all edits in this file?</span>
        <button type="button" className="btn" onClick={() => setConfirm(false)}>Keep editing</button>
        <button type="button" className="btn btn--danger" onClick={() => {
          setConfirm(false);
          onDiscard();
        }}>Discard all</button>
      </>
    );
  }
  return (
    <>
      <button
        type="button"
        className="btn"
        disabled={disabled || stale}
        title={stale ? "The original source changed. Save as copy cannot verify these edits." : "Write the staged edits to a new file without modifying the source"}
        onClick={onSaveCopy}
      >
        Save as copy…
      </button>
      <button
        type="button"
        className={`btn${discardDanger ? " btn--danger" : ""}`}
        disabled={disabled}
        onClick={() => setConfirm(true)}
      >
        Discard
      </button>
    </>
  );
}
