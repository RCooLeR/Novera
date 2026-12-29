import ConfirmModal from "../components/ConfirmModal";
import { errMessage } from "../api/services";
import { useStore } from "../state/store";
import { sessionWarnings } from "../state/sessionReview";

export default function FolderReview() {
  const request = useStore((state) => state.folderReview);
  if (!request) return null;
  const cancel = () => useStore.setState({ folderReview: null });
  const confirm = () => {
    const state = useStore.getState();
    if (state.folderReview !== request || request.workspaceInstanceId !== state.workspaceInstanceId) return;
    cancel();
    if (request.path === null) state.closeWorkspace();
    else void state.openWorkspace(request.path).catch((error) => state.setStatus(errMessage(error), "error"));
  };
  return (
    <ConfirmModal
      title={request.path ? "Switch folders?" : "Close this folder?"}
      body={<>
        {request.path && <p>Open <bdi>{request.path}</bdi></p>}
        {sessionWarnings(useStore.getState()).map((warning) => <p key={warning}>{warning}</p>)}
      </>}
      danger
      confirmLabel={request.path ? "Switch folders" : "Close folder"}
      onCancel={cancel}
      onConfirm={confirm}
    />
  );
}
