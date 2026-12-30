import { useState } from "react";
import { BigFile, errMessage, type RetainedEdit } from "../../../api/services";
import { useStore } from "../../../state/store";
import StagedEditRecovery from "./StagedEditRecovery";
import "./stagedEditRecovery.css";

// Keep the recovery controls outside the workspace. A missing source or
// unavailable previous root must not prevent copying the staged text.
export default function RetainedEdits() {
  const edits = useStore((state) => state.retainedEdits);
  const error = useStore((state) => state.retainedEditsError);
  const retry = useStore((state) => state.checkRetainedEdits);
  if (error) return (
    <div className="retained-edits" role="alert">
      <span>Could not check for staged edits. {error}</span>
      <button type="button" className="btn" onClick={() => void retry()}>Retry recovery</button>
    </div>
  );
  if (!edits.length) return null;
  return (
    <section className="retained-edits" aria-label="Recovered large-file edits">
      {edits.map((edit) => <RetainedFile key={edit.fileId + ":" + edit.revision} edit={edit} />)}
    </section>
  );
}

function RetainedFile({ edit }: { edit: RetainedEdit }) {
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function discard() {
    if (busy) return;
    setBusy(true);
    try {
      await BigFile.DiscardEdits(edit.fileId, edit.revision);
      useStore.setState((state) => ({
        retainedEdits: state.retainedEdits.filter((item) => item.fileId !== edit.fileId || item.revision !== edit.revision),
      }));
    } catch (cause) {
      setError(errMessage(cause));
      setConfirm(false);
      setBusy(false);
    }
  }

  return (
    <div className="retained-edits__file">
      <span><strong>{edit.savedCopy ? "Copy saved" : "Recovered edits"}</strong> · <bdi>{edit.path}</bdi></span>
      {confirm ? (
        <>
          <span>Discard these edits permanently?</span>
          <button type="button" className="btn" disabled={busy} onClick={() => setConfirm(false)}>Cancel</button>
          <button type="button" className="btn btn--danger" disabled={busy} onClick={() => void discard()}>Discard permanently</button>
        </>
      ) : (
        <>
          <span>Reopen the file to resume, or copy the edits here.</span>
          <StagedEditRecovery fileId={edit.fileId} revision={edit.revision} />
          <button type="button" className="btn" onClick={() => setConfirm(true)}>Discard…</button>
        </>
      )}
      {error && <span role="alert">{error}</span>}
    </div>
  );
}
