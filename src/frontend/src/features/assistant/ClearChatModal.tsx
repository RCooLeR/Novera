import ConfirmModal from "../../components/ConfirmModal";
import { useStore } from "../../state/store";

export default function ClearChatModal() {
  const open = useStore((s) => s.clearChatReviewOpen);
  const streaming = useStore((s) => s.chatStreaming);
  const cancel = useStore((s) => s.cancelClearChat);
  const clear = useStore((s) => s.clearChat);
  if (!open) return null;

  return (
    <ConfirmModal
      title="Clear this task?"
      body={streaming
        ? "This stops the response and clears the messages, draft and plan in this task. Files stay unchanged."
        : "This clears the messages, draft and plan in this task. Files and other tasks stay unchanged."}
      confirmLabel="Clear task"
      danger
      onCancel={cancel}
      onConfirm={clear}
    />
  );
}
