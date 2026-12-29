import { useEffect, useState } from "react";
import { AlertTriangle, Archive, ArchiveRestore, FileQuestion, RefreshCw, Trash2 } from "lucide-react";
import ConfirmModal from "../../components/ConfirmModal";
import { useStore } from "../../state/store";
import "./artifacts.css";

const baseName = (p: string) => p.replace(/\\/g, "/").split("/").filter(Boolean).pop() || p;

// Short relative time, e.g. "3m ago" / "2d ago".
function ago(ms: number): string {
  if (!ms) return "";
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
}

export default function ArtifactsView() {
  const artifacts = useStore((s) => s.artifacts);
  const artifactsError = useStore((s) => s.artifactsError);
  const loadArtifacts = useStore((s) => s.loadArtifacts);
  const setArchived = useStore((s) => s.setArtifactArchived);
  const deleteArtifact = useStore((s) => s.deleteArtifact);
  const openFile = useStore((s) => s.openFile);
  const workspaceTransitioning = useStore((s) => s.workspaceTransitioning);
  const workspaceInstanceId = useStore((s) => s.workspaceInstanceId);
  const [removing, setRemoving] = useState<{ id: string; workspace: number; path: string } | null>(null);
  const [showArchived, setShowArchived] = useState(false);

  useEffect(() => {
    void loadArtifacts();
    setRemoving(null);
    setShowArchived(false);
  }, [loadArtifacts, workspaceInstanceId]);

  const visible = artifacts.filter((a) => a.archived === showArchived);

  return (
    <div className="artifacts">
      <div className="artifacts__bar">
        <button
          className={`artifacts__filter ${!showArchived ? "active" : ""}`}
          aria-pressed={!showArchived}
          onClick={() => setShowArchived(false)}
        >
          Active
        </button>
        <button
          className={`artifacts__filter ${showArchived ? "active" : ""}`}
          aria-pressed={showArchived}
          onClick={() => setShowArchived(true)}
        >
          Archived
        </button>
        <button className="icon-btn" title="Refresh" aria-label="Refresh artifacts" disabled={workspaceTransitioning} onClick={() => void loadArtifacts()}>
          <RefreshCw size={13} />
        </button>
      </div>

      {artifactsError ? (
        <div className="artifacts__empty" role="alert">
          <AlertTriangle size={14} aria-hidden="true" /> {artifactsError}
        </div>
      ) : visible.length === 0 ? (
        <div className="artifacts__empty">
          {showArchived
            ? "No archived artifacts."
            : "No artifacts yet. Open a saved file and choose Save File as Artifact from the Tools menu."}
        </div>
      ) : (
        <div className="artifacts__list">
          {visible.map((a) => (
            <div key={a.id} className="artifacts__item">
              <button
                className="artifacts__main"
                title={a.missing ? "Content file is missing" : `Open ${a.path}`}
                disabled={a.missing || workspaceTransitioning}
                onClick={() => void openFile(a.path, baseName(a.path))}
              >
                <span className={`artifacts__kind kind--${a.kind}`}>{a.kind}</span>
                <span className="artifacts__title" title={a.title}>{a.title}</span>
                {a.missing ? (
                  <FileQuestion size={13} className="artifacts__warn" />
                ) : a.stale ? (
                  <AlertTriangle size={13} className="artifacts__warn" />
                ) : null}
              </button>
              <div className="artifacts__meta">
                <span className="artifacts__path" title={a.path}>{a.path}</span>
                <span className="artifacts__time">{ago(a.updatedAt)}</span>
              </div>
              {a.sources && a.sources.length > 0 && (
                <div className="artifacts__lineage" title={a.sources.join(", ")}>
                  From {a.sources.join(", ")}
                </div>
              )}
              {(a.stale || a.missing) && (
                <span className="artifacts__stale">{a.missing ? "File missing" : "Source changed"}</span>
              )}
              <div className="artifacts__actions">
                <button
                  className="icon-btn"
                  title={a.archived ? "Restore" : "Archive"}
                  aria-label={`${a.archived ? "Restore" : "Archive"} ${a.title}`}
                  disabled={workspaceTransitioning}
                  onClick={() => void setArchived(a.id, !a.archived)}
                >
                  {a.archived ? <ArchiveRestore size={13} /> : <Archive size={13} />}
                </button>
                <button
                  className="icon-btn"
                  title="Remove from registry (keeps the file)"
                  aria-label={`Remove ${a.title} from the artifact registry`}
                  disabled={workspaceTransitioning}
                  onClick={() => setRemoving({ id: a.id, workspace: workspaceInstanceId, path: a.path })}
                >
                  <Trash2 size={13} />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
      <p className="artifacts__registry">Saved in <code>.novera/artifacts.json</code> in this workspace.</p>
      {removing && removing.workspace === workspaceInstanceId && (
        <ConfirmModal
          title="Remove artifact from the registry?"
          body={<>The file <bdi>{removing.path}</bdi> will stay in the workspace.</>}
          confirmLabel="Remove entry"
          danger
          confirmDisabled={workspaceTransitioning || !artifacts.some((a) => a.id === removing.id && a.path === removing.path)}
          onConfirm={() => {
            setRemoving(null);
            if (useStore.getState().workspaceInstanceId === removing.workspace) void deleteArtifact(removing.id);
          }}
          onCancel={() => setRemoving(null)}
        />
      )}
    </div>
  );
}
