import { useLayoutEffect } from "react";
import { useShallow } from "zustand/react/shallow";
import RecoveryBoundary from "../components/RecoveryBoundary";
import Splitter from "../components/Splitter";
import { AssistantPanel } from "../features/assistant";
import { selectPanelLayout, useStore } from "../state/store";
import SideBar from "./SideBar";
import { StatusNotice } from "./StatusBar";
import WorkspaceDock from "./WorkspaceDock";

export default function Workbench() {
  const layout = useStore(useShallow(selectPanelLayout));
  const setViewport = useStore((s) => s.setViewport);
  const setPreset = useStore((s) => s.setLayoutPreset);
  const preset = useStore((s) => s.layoutPreset);
  const resizeAssistant = useStore((s) => s.resizeAssistant);
  const toggleAssistant = useStore((s) => s.toggleAssistant);
  const root = useStore((s) => s.root);
  const workspaceInstanceId = useStore((s) => s.workspaceInstanceId);

  useLayoutEffect(() => {
    const measure = () => setViewport(window.innerWidth, window.innerHeight);
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [setViewport]);

  // Preserve component identity across presets and temporary fits. Hiding a
  // pane must never close a file, restart a shell or forget an approval.
  return (
    <main
      className="workbench"
      style={{ gridTemplateColumns: `${layout.sidebarWidth}px ${layout.assistantWidth}px minmax(0, 1fr)` }}
    >
      <SideBar layout={layout} />
      <section
        className="workbench__conversation"
        id="conversation"
        aria-label="Conversation"
        hidden={!layout.showAssistant}
      >
        <RecoveryBoundary label="assistant" resetKey={workspaceInstanceId}>
          <AssistantPanel key={root} visible={layout.showAssistant} singlePane={layout.singlePane} />
        </RecoveryBoundary>
        {layout.showWorkspace && layout.showAssistant && (
          <Splitter
            axis="x"
            side="right"
            value={layout.assistantWidth}
            min={layout.minAssistantWidth}
            max={layout.maxAssistantWidth}
            label="Resize conversation"
            controls="conversation"
            onResize={resizeAssistant}
          />
        )}
      </section>
      <section className="workbench__workspace" aria-label="Workspace" hidden={!layout.showWorkspace}>
        <WorkspaceDock
          layout={layout}
          onTogglePreset={() => setPreset(preset === "conversation" ? "workspace" : "conversation")}
          onToggleConversation={toggleAssistant}
        />
      </section>
      {!layout.showWorkspace && <StatusNotice />}
    </main>
  );
}
