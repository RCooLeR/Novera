import { useState } from "react";
import ConfirmModal from "../components/ConfirmModal";
import { Clock, FolderOpen, Settings } from "lucide-react";
import { ThemeSelect } from "../features/settings";
import { useStore } from "../state/store";
import { errMessage } from "../api/services";
import AppMenu from "./AppMenu";

function baseName(p: string): string {
  const parts = p.replace(/\\/g, "/").split("/").filter(Boolean);
  return parts[parts.length - 1] || p;
}

export default function Welcome() {
  const pickAndOpen = useStore((s) => s.pickAndOpen);
  const requestFolderChange = useStore((s) => s.requestFolderChange);
  const restoring = useStore((s) => s.restoringWorkspace);
  const recents = useStore((s) => s.recents);
  const clearRecentFolders = useStore((s) => s.clearRecentFolders);
  const [confirmClear, setConfirmClear] = useState(false);
  const setStatus = useStore((s) => s.setStatus);
  const openSettings = useStore((s) => s.openSettings);
  const switching = useStore((s) => s.workspaceTransitioning && !s.restoringWorkspace);
  const model = useStore((s) => s.settings?.llm.model);

  const openRecent = (path: string) => {
    // requestFolderChange rejects if the folder was moved/deleted — surface it instead
    // of an unhandled promise rejection.
    requestFolderChange(path).catch((e) => setStatus(errMessage(e), "error"));
  };

  return (
    <div className="welcome">
      <div className="welcome__menu"><AppMenu /></div>
      <div className="welcome__card">
        <img className="welcome__logo" src="/novera-logo.png" alt="" />
        <h1 className="welcome__title">Novera</h1>
        <div className="welcome__sub">Local-first AI workbench</div>
        <div className="welcome__actions">
          <button className="btn btn--primary" disabled={switching} onClick={() => void pickAndOpen()}>
            <FolderOpen size={16} aria-hidden="true" /> {switching ? "Opening…" : "Open Folder"}
          </button>
        </div>
        {restoring && (
          <div className="welcome__restore" role="status">
            <span>Reopening <bdi>{restoring}</bdi>…</span>
            <button className="btn" onClick={() => void requestFolderChange(null)}>Skip</button>
          </div>
        )}
        {recents.length > 0 && (
          <div className="welcome__recents">
            <div className="welcome__recent-head">
              <h2>Recent</h2>
              <button className="titlebar__btn" disabled={switching || !!restoring} onClick={() => setConfirmClear(true)}>Clear list…</button>
            </div>
            {recents.slice(0, 6).map((r) => (
              <button key={r} className="welcome__recent" disabled={switching} onClick={() => openRecent(r)} title={r}>
                <Clock size={15} aria-hidden="true" />
                <span>{baseName(r)}</span>
                <small>{r}</small>
              </button>
            ))}
          </div>
        )}
        {confirmClear && (
          <ConfirmModal title="Clear recent folders?" confirmLabel="Clear list" danger
            body="Remove all recent paths and the last folder from startup. Your folders and files stay on disk."
            onCancel={() => setConfirmClear(false)} onConfirm={() => { setConfirmClear(false); void clearRecentFolders(); }} />
        )}
        <div className="welcome__options">
          <span title={model}>{model ? `Model · ${model}` : "No model selected"}</span>
          <button className="titlebar__btn" aria-haspopup="dialog" onClick={openSettings}>
            <Settings size={15} aria-hidden="true" /> Settings
          </button>
          <ThemeSelect />
        </div>
      </div>
    </div>
  );
}
