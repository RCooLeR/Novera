import { Plus } from "lucide-react";
import { useStore } from "../../state/store";
import { conversationTitle } from "./conversationTitle";

function focusConversation() {
  useStore.getState().showConversation();
  requestAnimationFrame(() => {
    const conversation = document.getElementById("conversation");
    const target = conversation?.querySelector<HTMLElement>('[data-pending="true"], textarea:not(:disabled)');
    target?.focus();
  });
}

export default function Tasks() {
  const title = useStore((s) => s.chat.length ? conversationTitle(s.chat) : "Draft");
  const pending = useStore((s) => s.chat.filter((message) => message.approval === "pending").length);
  const streaming = useStore((s) => s.chatStreaming);
  const hasTask = useStore((s) => !!s.chat.length || !!s.chatDraft);
  const busy = useStore((s) => s.conversationResetting || s.workspaceTransitioning || s.taskSwitching || s.chatStreaming);
  const selectTask = useStore((s) => s.selectTask);
  const pausedTasks = useStore((s) => s.pausedTasks);

  return (
    <section className="tasks" aria-label="Tasks">
      <button className="btn btn--primary" disabled={busy} onClick={() => hasTask ? void selectTask() : focusConversation()}>
        <Plus size={15} aria-hidden="true" /> New task
      </button>
      <h2>This session</h2>
      {hasTask ? (
        <button className="tasks__current" aria-current="true" onClick={focusConversation} title={title}>
          <span className={pending ? "tasks__dot tasks__dot--pending" : "tasks__dot"} />
          <bdi>{title}</bdi>
        </button>
      ) : (
        <p>No messages yet</p>
      )}
      {pending > 0 && (
        <button className="tasks__review" onClick={focusConversation}>
          Review {pending} pending {pending === 1 ? "action" : "actions"}
        </button>
      )}
      {streaming && <p role="status">Finish or stop the response to switch tasks.</p>}
      {pausedTasks.map((task) => {
        const label = task.chat.length ? conversationTitle(task.chat) : "Draft";
        return (
          <button
            className="tasks__current tasks__paused"
            key={task.taskId}
            title={label}
            disabled={busy}
            onClick={() => void selectTask(task.taskId)}
          >
            <span className="tasks__dot" />
            <bdi>{label}</bdi>
          </button>
        );
      })}
    </section>
  );
}
