import { Files, Search, GitBranch, Database, Package, MessageSquare, type LucideIcon } from "lucide-react";
import { useStore, type ViewId } from "../state/store";

const VIEWS: { id: ViewId; icon: LucideIcon; label: string }[] = [
  { id: "tasks", icon: MessageSquare, label: "Tasks" },
  { id: "explorer", icon: Files, label: "Files" },
  { id: "search", icon: Search, label: "Search" },
  { id: "git", icon: GitBranch, label: "Source Control" },
  { id: "db", icon: Database, label: "Database" },
  { id: "artifacts", icon: Package, label: "Artifacts" },
];

export default function ActivityBar({ compact = false }: { compact?: boolean }) {
  const view = useStore((s) => s.view);
  const setView = useStore((s) => s.setView);
  const drawer = useStore((s) => s.sidebarDrawerOpen);
  const dismiss = useStore((s) => s.closeSidebarDrawer);
  const pending = useStore((s) => s.chat.some((message) => message.approval === "pending"));

  return (
    <nav className="activitybar" aria-label="Workspace navigation">
      {VIEWS.map(({ id, icon: Icon, label }) => (
        <button
          key={id}
          className="activitybar__item"
          title={label}
          aria-label={label}
          aria-pressed={view === id}
          aria-expanded={compact ? view === id && drawer : undefined}
          aria-controls="sidebar-content"
          onClick={() => compact && view === id && drawer ? dismiss() : setView(id)}
        >
          <Icon size={16} strokeWidth={1.8} aria-hidden="true" />
          {id === "tasks" && pending && <span className="activitybar__pending" title="Approval pending" />}
        </button>
      ))}
    </nav>
  );
}
