import { useState } from "react";
import ConfirmModal from "../../components/ConfirmModal";
import { errMessage } from "../../api/services";
import { useStore } from "../../state/store";

export default function CredentialRecovery({ disabled }: { disabled: boolean }) {
  const available = useStore((state) => state.credentialResetAvailable);
  const reset = useStore((state) => state.resetUnreadableCredentials);
  const [confirming, setConfirming] = useState(false);
  const [backup, setBackup] = useState("");
  const [error, setError] = useState("");

  const recover = async () => {
    setError("");
    try {
      setBackup(await reset());
      setConfirming(false);
    } catch (cause) {
      setError(errMessage(cause));
    }
  };

  if (backup) {
    return (
      <p role="status" className="settingsv__note">
        The original credential file is in <code>{backup}</code> in the Novera configuration folder.
        Re-enter any API keys and database passwords you still need.
      </p>
    );
  }
  if (!available) return null;
  return (
    <>
      <button type="button" className="btn settingsv__reset" disabled={disabled} onClick={() => setConfirming(true)}>
        Back up and reset credentials…
      </button>
      {confirming && (
        <ConfirmModal
          title="Back up and reset all saved credentials?"
          body={
            <>
              Novera will move the unreadable <code>secrets.json</code> to a private backup folder
              and start with an empty store. You will need to enter API keys and database passwords again.
              Saved connections and workspace files will stay in place.
              {error && <p role="alert">{error}</p>}
            </>
          }
          danger
          confirmDisabled={disabled}
          confirmLabel="Back up and reset"
          onCancel={() => { setError(""); setConfirming(false); }}
          onConfirm={() => void recover()}
        />
      )}
    </>
  );
}
