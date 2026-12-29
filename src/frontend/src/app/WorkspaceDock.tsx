import { Maximize2, MessageSquare, Minimize2, PanelBottom } from "lucide-react";
import { lazy, Suspense } from "react";
import { EditorTabs, editorTabId } from "../features/editor";
import type { PanelLayout } from "../lib/ui/layoutSizing";
import { useStore } from "../state/store";
import Panel from "./Panel";
import { StatusNotice, WorkspaceFooter } from "./StatusBar";

const EditorPane = lazy(() => import("../features/editor/EditorPaneRouter"));

export default function WorkspaceDock({ layout, onTogglePreset, onToggleConversation }: {
  layout: PanelLayout;
  onTogglePreset: () => void;
  onToggleConversation: () => void;
}) {
  const activeTabIndex = useStore((state) => state.tabs.findIndex((tab) => tab.path === state.activePath));
  const preset = useStore((state) => state.layoutPreset);
  const hasApproval = useStore((state) => state.chat.some((message) => message.approval === "pending" && Boolean(message.callId)));
  const panelVisible = useStore((state) => state.panelVisible);
  const panelMounted = useStore((state) => state.panelMounted);
  const togglePanel = useStore((state) => state.togglePanel);
  const conversationLabel = layout.showAssistant ? "Hide conversation" : `Show conversation${hasApproval ? " (approval pending)" : ""}`;
  const resizeLabel = preset === "conversation" ? "Give the workspace more room" : "Give the conversation more room";
  const ResizeIcon = preset === "conversation" ? Maximize2 : Minimize2;

  return (
    <div className="workspace-dock">
      <span className="sr-only" role="status">
        {!layout.showAssistant && hasApproval ? "An agent action is waiting for your review. Open Conversation." : ""}
      </span>
      <div className="editor-area workspace-dock__editor">
        <div className="workspace-dock__toolbar">
          <EditorTabs />
          <div className="workspace-dock__actions" role="group" aria-label="Workspace layout">
            {layout.showAssistant && layout.showWorkspace && !layout.singlePane && (
              <button type="button" className="icon-btn" title={resizeLabel} aria-label={resizeLabel} onClick={onTogglePreset}>
                <ResizeIcon size={15} aria-hidden="true" />
              </button>
            )}
            <button
              type="button"
              className={layout.showAssistant ? "icon-btn" : "workspace-dock__conversation"}
              title={conversationLabel}
              aria-label={conversationLabel}
              onClick={onToggleConversation}
            >
              <MessageSquare size={15} aria-hidden="true" />
              {!layout.showAssistant && <span>Conversation</span>}
              {!layout.showAssistant && hasApproval && <span className="workspace-dock__approval" aria-hidden="true" />}
            </button>
            <button
              type="button"
              className="icon-btn workspace-dock__panel-button"
              title={panelVisible ? "Hide bottom panel" : "Show bottom panel"}
              aria-label="Bottom panel"
              aria-pressed={panelVisible}
              aria-controls={panelMounted ? "workspace-bottom-panel" : undefined}
              onClick={togglePanel}
            >
              <PanelBottom size={15} aria-hidden="true" />
            </button>
          </div>
        </div>
        <div
          id="editor-tabpanel"
          className="editor-host"
          role={activeTabIndex >= 0 ? "tabpanel" : undefined}
          aria-labelledby={activeTabIndex >= 0 ? editorTabId(activeTabIndex) : undefined}
        >
          <Suspense fallback={<div className="editor-placeholder" role="status">Loading editor…</div>}>
            <EditorPane />
          </Suspense>
        </div>
        <WorkspaceFooter visible={layout.showWorkspace} />
      </div>
      {panelMounted && <Panel layout={layout} hidden={!panelVisible} />}
      {layout.showWorkspace && <StatusNotice />}
    </div>
  );
}
