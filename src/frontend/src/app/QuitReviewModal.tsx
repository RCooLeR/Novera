import { useEffect, useRef, useState } from "react";
import { Application } from "@wailsio/runtime";
import { ChevronRight } from "lucide-react";
import { cancelSessionClose, closeIdentity, confirmSessionClose, sessionWarnings } from "../state/sessionReview";
import { errMessage } from "../api/services";
import { useDialogFocus } from "../hooks/useDialogFocus";
import { isUnsavedResourceTab, useStore, type Tab } from "../state/store";

function reviewReason(tab: Tab) {
  if (tab.largeFileDirty) return "Save a copy";
  if (tab.recovery) return "Save As required";
  if (tab.staleOnDisk) return "Changed on disk";
  return "";
}

// The native close was already refused. Start a fresh close request only
// after every reviewed draft was saved and the live store is still clean.
export default function QuitReviewModal() {
  const tabs = useStore((state) => state.tabs);
  const workspace = useStore((state) => state.workspaceInstanceId);
  const close = useStore((state) => state.closeQuitReview);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const cancelRef = useRef<HTMLButtonElement>(null);
  const cancelled = useRef(false);
  const cancel = () => {
    cancelled.current = true;
    close();
  };
  useEffect(() => {
    cancelled.current = false;
    return () => { cancelled.current = true; };
  }, []);
  const dialogRef = useDialogFocus(true, cancel, cancelRef);
  const dirty = tabs.filter(isUnsavedResourceTab);
  const needsReview = dirty.some(reviewReason);
  const warnings = useStore((state) => sessionWarnings(state, "quit").join(" "));
  const pending = useStore((state) => state.workspaceTransitioning || state.saveCopyBusy);
  const reviewId = useStore(closeIdentity);

  useEffect(() => {
    if (!saving && !dirty.length && !warnings && !error) close();
  }, [close, dirty.length, error, saving, warnings]);

  const review = (tab: Tab) => {
    const state = useStore.getState();
    if (state.workspaceInstanceId === workspace && state.tabs.some((item) => item.instanceId === tab.instanceId)) {
      state.setActive(tab.path);
    }
    close();
  };

  const saveAndQuit = async () => {
    if (saving || needsReview || (dirty.length && pending) || (!dirty.length && !warnings && !error)) return;
    setSaving(true);
    setError("");
    try {
      for (const draft of dirty) {
        const state = useStore.getState();
        const current = state.tabs.find((tab) => tab.instanceId === draft.instanceId);
        if (
          state.workspaceInstanceId !== workspace || state.workspaceTransitioning ||
          !current || current.path !== draft.path || current.revision !== draft.revision ||
          current.content !== draft.content || reviewReason(current)
        ) {
          setError("The files changed during save. Review the remaining changes.");
          return;
        }
        const result = await state.saveTab(draft.path);
        if (cancelled.current) return;
        if (!result.ok) {
          setError(result.message || `Couldn’t save ${draft.path}.`);
          return;
        }
        if (result.warning) {
          setError(`Saved ${draft.path}. ${result.warning}`);
          return;
        }
      }
      const state = useStore.getState();
      if (state.workspaceInstanceId !== workspace || state.tabs.some(isUnsavedResourceTab)) {
        setError("There are new changes to review before quitting.");
        return;
      }
      if (sessionWarnings(state, "quit").join(" ") !== warnings || closeIdentity(state) !== reviewId) {
        setError("The active work changed. Review it before quitting.");
        return;
      }
      if (warnings) confirmSessionClose(state);
      close();
      await Application.Quit();
    } catch (error) {
      cancelSessionClose();
      const message = errMessage(error);
      if (useStore.getState().quitReviewOpen) setError(message);
      else useStore.getState().setStatus(message, "error");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-overlay" onMouseDown={cancel}>
      <div
        ref={dialogRef}
        className="modal quit-review"
        role="dialog"
        aria-modal="true"
        aria-labelledby="quit-title"
        aria-describedby="quit-description"
        aria-busy={saving}
        tabIndex={-1}
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="modal__title" id="quit-title">{dirty.length ? "Unsaved changes" : "End this session?"}</div>
        <div className="modal__text" id="quit-description">
          {dirty.length > 0 && (needsReview
            ? "Open the marked files to resolve changes or save a copy before quitting."
            : "Save changes before quitting Novera? Select a file to review it in the editor.")}
          {warnings && <p>{warnings}</p>}
        </div>
        <ul className="quit-review__files">
          {dirty.map((tab) => (
            <li key={tab.instanceId}>
              <button disabled={saving} onClick={() => review(tab)}>
                <code>{tab.recovery ? tab.name : tab.path}</code>
                {reviewReason(tab) && <span>{reviewReason(tab)}</span>}
                <ChevronRight size={14} aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
        {error && <div className="modal__error" role="alert">{error}</div>}
        <div className="modal__actions">
          <button className="btn" ref={cancelRef} onClick={cancel}>Cancel</button>
          {!needsReview && !(dirty.length && pending) && (
            <button className="btn btn--primary" disabled={saving} onClick={() => void saveAndQuit()}>
              {saving ? "Saving…" : dirty.length ? "Save All & Quit" : pending ? "Quit anyway" : "End session & quit"}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
