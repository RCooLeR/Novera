import { PanelLeftClose, X } from "lucide-react";
import { useStore } from "../state/store";
import AppMenu from "./AppMenu";

export default function TitleBar({ compact }: { compact: boolean }) {
  const hide = useStore((s) => s.toggleSidebar);
  const dismiss = useStore((s) => s.closeSidebarDrawer);
  const label = compact ? "Close sidebar panel" : "Hide sidebar (Ctrl+B)";
  const Icon = compact ? X : PanelLeftClose;
  return (
    <div className="sidebar-title">
      <img src="/novera-logo.png" alt="" width={20} height={20} />
      <strong>Novera</strong>
      <button className="icon-btn" title={label} aria-label={label} onClick={compact ? dismiss : hide}>
        <Icon size={16} aria-hidden="true" />
      </button>
      <AppMenu compact />
    </div>
  );
}
