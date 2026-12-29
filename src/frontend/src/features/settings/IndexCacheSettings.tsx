import { useRef, useState } from "react";
import { BigFile, errMessage } from "../../api/services";
import ConfirmModal from "../../components/ConfirmModal";
import { useStore } from "../../state/store";

export default function IndexCacheSettings() {
  const enabled = useStore((s) => !s.settings?.disableIndexCache);
  const savePreference = useStore((s) => s.savePreference);
  const [review, setReview] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [feedback, setFeedback] = useState("");
  const [error, setError] = useState("");
  const requested = useRef(false);

  async function clear() {
    if (requested.current) return;
    requested.current = true;
    setReview(false);
    setClearing(true);
    setFeedback("");
    setError("");
    try {
      const removed = await BigFile.ClearIndexCache();
      setFeedback(removed === 1 ? "Cleared one index." : "Cleared " + removed + " indexes.");
    } catch (cause) {
      setError(errMessage(cause));
    } finally {
      requested.current = false;
      setClearing(false);
    }
  }

  return (
    <section className="settingsv__group">
      <h3>Large files</h3>
      <label className="settingsv__row settingsv__check">
        <input
          type="checkbox"
          checked={enabled}
          disabled={clearing}
          onChange={(event) => void savePreference({ disableIndexCache: !event.target.checked })}
        />
        <span>Keep line indexes on this device</span>
      </label>
      <p className="settingsv__note">Indexes help reopen large files. Turning this off leaves existing indexes on disk.</p>
      <div className="settingsv__actions">
        <button type="button" className="btn" disabled={clearing} onClick={() => setReview(true)}>
          {clearing ? "Clearing…" : "Clear saved indexes"}
        </button>
        {feedback && <span role="status">{feedback}</span>}
      </div>
      {error && <p className="settingsv__error" role="alert">{error}</p>}
      {review && (
        <ConfirmModal
          title="Clear saved line indexes?"
          body="Novera will remove its saved line indexes for all folders. Your files will stay unchanged. If caching is on, Novera can build indexes again."
          confirmLabel="Clear indexes"
          danger
          onCancel={() => setReview(false)}
          onConfirm={() => void clear()}
        />
      )}
    </section>
  );
}
