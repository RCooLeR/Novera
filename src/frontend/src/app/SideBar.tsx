import { ChevronsDownUp, FilePlus, FolderPlus, Menu, RefreshCw } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import Splitter from "../components/Splitter";
import TrustPrompt from "../components/TrustPrompt";
import { ArtifactsView } from "../features/artifacts";
import { Tasks } from "../features/assistant";
import { DatabasePanel } from "../features/db";
import { FileTree } from "../features/explorer";
import { SourceControl } from "../features/git";
import { Search } from "../features/search";
import type { PanelLayout } from "../lib/ui/layoutSizing";
import { useStore } from "../state/store";
import ActivityBar from "./ActivityBar";
import FolderSwitcher from "./FolderSwitcher";
import SidebarFooter from "./SidebarFooter";
import TitleBar from "./TitleBar";

function SidebarHeader() {
  const view = useStore((s) => s.view);
  const trusted = useStore((s) => s.workspaceTrusted);
  const refreshTree = useStore((s) => s.refreshTree);
  const loadGitStatus = useStore((s) => s.loadGitStatus);
  const startNewFile = useStore((s) => s.startNewFile);
  const startNewFolder = useStore((s) => s.startNewFolder);
  if (view === "tasks") return null;
  const titles = { explorer: "Files", search: "Search", git: "Source Control", db: "Database", artifacts: "Artifacts" };

  return (
    <div className="sidebar__header">
      <h2>{titles[view]}</h2>
      {view === "explorer" && (
        <div className="sidebar__actions">
          <button className="icon-btn" title="New File" aria-label="New file" onClick={() => startNewFile("")}>
            <FilePlus size={14} />
          </button>
          <button className="icon-btn" title="New Folder" aria-label="New folder" onClick={() => startNewFolder("")}>
            <FolderPlus size={14} />
          </button>
          <button className="icon-btn" title="Refresh" aria-label="Refresh files" onClick={() => void refreshTree()}>
            <RefreshCw size={14} />
          </button>
          <button className="icon-btn" title="Collapse all" aria-label="Collapse all" onClick={() => useStore.setState({ expanded: { "": true } })}>
            <ChevronsDownUp size={14} />
          </button>
        </div>
      )}
      {view === "git" && trusted && (
        <button className="icon-btn" title="Refresh" aria-label="Refresh source control" onClick={() => void loadGitStatus()}>
          <RefreshCw size={14} />
        </button>
      )}
    </div>
  );
}

// Avoid background loads before a view is requested. Once open, preserve
// unsubmitted forms and scroll position across navigation and rail changes.
function SidebarView({ active, children }: { active: boolean; children: ReactNode }) {
  const [visited, setVisited] = useState(active);
  useEffect(() => {
    if (active) setVisited(true);
  }, [active]);
  return active || visited ? <div className="sidebar__body" hidden={!active}>{children}</div> : null;
}

function SidebarContent({ visible }: { visible: boolean }) {
  const view = useStore((s) => s.view);
  const trusted = useStore((s) => s.workspaceTrusted);
  return (
    <>
      <SidebarHeader />
      <SidebarView active={view === "tasks"}><Tasks /></SidebarView>
      <SidebarView active={view === "explorer"}><FileTree /></SidebarView>
      <SidebarView active={view === "search"}><Search /></SidebarView>
      <SidebarView active={view === "git"}>{trusted ? <SourceControl /> : <TrustPrompt feature="Git" />}</SidebarView>
      <SidebarView active={view === "db"}><DatabasePanel visible={visible && view === "db"} /></SidebarView>
      <SidebarView active={view === "artifacts"}><ArtifactsView /></SidebarView>
    </>
  );
}

export default function SideBar({ layout }: { layout: PanelLayout }) {
  const root = useStore((s) => s.root);
  const drawer = useStore((s) => s.sidebarDrawerOpen);
  const closeDrawer = useStore((s) => s.closeSidebarDrawer);
  const toggleSidebar = useStore((s) => s.toggleSidebar);
  const resizeSidebar = useStore((s) => s.resizeSidebar);
  const compact = layout.sidebarMode === "compact";
  const expanded = layout.sidebarMode === "expanded";
  const visible = expanded || (compact && drawer);
  const sidebar = useRef<HTMLElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const activeView = useStore((s) => s.view);
  const restoreSidebar = () => {
    toggleSidebar();
    requestAnimationFrame(() => sidebar.current
      ?.querySelector<HTMLButtonElement>('.activitybar__item[aria-pressed="true"]')?.focus());
  };

  useEffect(() => {
    if (!drawer || !compact) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || useStore.getState().fileMenu ||
        document.querySelector('[aria-modal="true"]')) return;
      closeDrawer();
      sidebar.current?.querySelector<HTMLButtonElement>('.activitybar__item[aria-pressed="true"]')?.focus();
    };
    const outside = (event: Event) => {
      if (!(event.target instanceof Element) || sidebar.current?.contains(event.target)) return;
      if (!event.target.closest('.ctxmenu, [aria-modal="true"]')) closeDrawer();
    };
    content.current?.focus();
    window.addEventListener("keydown", onKey);
    window.addEventListener("pointerdown", outside);
    window.addEventListener("focusin", outside);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("pointerdown", outside);
      window.removeEventListener("focusin", outside);
    };
  }, [compact, drawer, activeView, closeDrawer]);

  return (
    <aside className={`sidebar sidebar--${layout.sidebarMode}`} aria-label="Sidebar" ref={sidebar}>
      {layout.sidebarMode === "hidden" && (
        <button className="sidebar__restore" title="Show sidebar (Ctrl+B)" aria-label="Show sidebar" onClick={restoreSidebar}>
          <Menu size={18} />
        </button>
      )}
      {compact && (
        <div className="sidebar__rail">
          <img src="/novera-logo.png" width={22} height={22} alt="Novera" />
          <ActivityBar compact />
          <SidebarFooter compact />
        </div>
      )}
      <div
        ref={content}
        className="sidebar__content"
        id="sidebar-content"
        tabIndex={-1}
        hidden={!visible}
      >
        {visible && <TitleBar compact={compact} />}
        {visible && <FolderSwitcher key={`folder-${root}`} />}
        {!compact && <ActivityBar />}
        <SidebarContent key={`views-${root}`} visible={visible} />
        {!compact && <SidebarFooter />}
      </div>
      {expanded && (
        <Splitter
          axis="x"
          side="right"
          onResize={resizeSidebar}
          value={layout.sidebarWidth}
          min={layout.minSidebarWidth}
          max={layout.maxSidebarWidth}
          controls="sidebar-content"
          label="Resize sidebar"
        />
      )}
    </aside>
  );
}
