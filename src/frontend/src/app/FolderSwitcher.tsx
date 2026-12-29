import { ChevronDown, Folder, FolderOpen, Shield, X } from "lucide-react";
import { useRef, useState } from "react";
import { errMessage } from "../api/services";
import { useStore } from "../state/store";

export default function FolderSwitcher() {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const name = useStore((s) => s.wsName);
  const root = useStore((s) => s.root);
  const recents = useStore((s) => s.recents);
  const branch = useStore((s) => s.gitStatus?.available ? s.gitStatus.branch : "");
  const trusted = useStore((s) => s.workspaceTrusted);
  const requestTrust = useStore((s) => s.requestWorkspaceTrust);
  const waiting = useStore((s) => !!s.trustRequestId || s.workspaceTransitioning);

  const choose = (action?: () => void) => {
    setOpen(false);
    trigger.current?.focus();
    action?.();
  };

  return (
    <div
      className="folder-switcher"
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) setOpen(false);
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && open) {
          event.preventDefault();
          choose();
        }
      }}
    >
      <button
        ref={trigger}
        className="folder-switcher__current"
        title={root}
        aria-expanded={open}
        aria-label={`Switch folder, current folder ${name}`}
        onClick={() => setOpen(!open)}
        disabled={waiting}
      >
        <Folder size={16} aria-hidden="true" />
        <bdi>{name}</bdi>
        {trusted && branch && <small title={branch}>{branch}</small>}
        <ChevronDown size={13} aria-hidden="true" />
      </button>
      {!trusted && (
        <button
          className="folder-switcher__trust"
          title="Restricted. Review folder trust for Git, Terminal and Agent"
          disabled={waiting}
          onClick={requestTrust}
        >
          <Shield size={13} aria-hidden="true" /> Restricted
        </button>
      )}
      {open && (
        <div className="folder-switcher__list" role="group" aria-label="Workspace folders">
          <button onClick={() => choose(() => void useStore.getState().pickAndOpen())}>
            <FolderOpen size={14} aria-hidden="true" /> Open Folder…
          </button>
          {recents.filter((path) => path !== root).map((path) => (
            <button key={path} title={path} onClick={() => choose(() => {
              const state = useStore.getState();
              void state.requestFolderChange(path).catch((error) => state.setStatus(errMessage(error), "error"));
            })}>
              <Folder size={14} aria-hidden="true" /> <bdi>{path}</bdi>
            </button>
          ))}
          <button onClick={() => choose(() => void useStore.getState().requestFolderChange(null))}>
            <X size={14} aria-hidden="true" /> Close Folder
          </button>
        </div>
      )}
    </div>
  );
}
