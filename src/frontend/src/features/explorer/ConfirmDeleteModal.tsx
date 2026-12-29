import { useStore } from "../../state/store";
import ConfirmModal from "../../components/ConfirmModal";
import { displayPath } from "../../lib/workspace/displayPath";

export default function ConfirmDeleteModal() {
  const pd = useStore((s) => s.pendingDelete);
  const root = useStore((s) => s.root);
  const confirm = useStore((s) => s.confirmDelete);
  const cancel = useStore((s) => s.cancelDelete);

  if (!pd) return null;

  const target = displayPath(root, pd.rel);
  const kind = pd.isDir ? "folder" : "file";

  return (
    <ConfirmModal
      title={`Permanently delete ${kind}?`}
      body={
        <>
          <code style={{ display: "block", overflowWrap: "anywhere", whiteSpace: "pre-wrap" }}><bdi>{target}</bdi></code>
          {pd.isDir ? "This deletes the folder and all files and subfolders in it." : "This deletes the file from disk."} This can't be undone.
        </>
      }
      confirmDisabled={!pd.review}
      confirmLabel={pd.review ? "Delete " + kind : "Checking item…"}
      fallbackFocus='.sidebar [role="tree"]'
      danger
      onConfirm={() => void confirm()}
      onCancel={cancel}
    />
  );
}
