import { X } from "lucide-react";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { useStore } from "../state/store";
import type { PanelLayout } from "../lib/ui/layoutSizing";
import { nextLinearIndex, type LinearNavigationKey } from "../lib/ui/keyboardNavigation";
import { ProblemsView } from "../features/problems";
import { JobsView } from "../features/jobs";
import Splitter from "../components/Splitter";
import TrustPrompt from "../components/TrustPrompt";

const TerminalView = lazy(() => import("../features/terminal/TerminalView"));
const PANEL_TABS = ["terminal", "problems", "jobs"] as const;
const PANEL_LABELS = { terminal: "Terminal", problems: "Problems", jobs: "Jobs" } as const;
const panelTabId = (tab: string) => `workspace-panel-tab-${tab}`;
const panelViewId = (tab: string) => `workspace-panel-view-${tab}`;

export default function Panel({ layout, hidden = false }: { layout: PanelLayout; hidden?: boolean }) {
  const togglePanel = useStore((s) => s.togglePanel);
  const resizePanel = useStore((s) => s.resizePanel);
  const panelTab = useStore((s) => s.panelTab);
  const workspaceTrusted = useStore((s) => s.workspaceTrusted && !s.workspaceTransitioning);
  const setPanelTab = useStore((s) => s.setPanelTab);
  const diagnostics = useStore((s) => s.diagnostics);
  const problemCount = diagnostics?.items.length ?? 0;
  const runningJobs = useStore((s) =>
    s.jobs.filter((job) => job.status === "running").length + (s.bigFileJob ? 1 : 0),
  );
  const [terminalMounted, setTerminalMounted] = useState(panelTab === "terminal");
  const tabs = useRef<Array<HTMLButtonElement | null>>([]);

  useEffect(() => {
    if (panelTab === "terminal") {
      setTerminalMounted(true);
    }
  }, [panelTab]);

  return (
    <section id="workspace-bottom-panel" className="panel" aria-label="Bottom panel" hidden={hidden} style={{ height: layout.panelHeight }}>
      <Splitter
        axis="y"
        side="top"
        value={layout.panelHeight}
        min={layout.minPanelHeight}
        max={layout.maxPanelHeight}
        label="Resize bottom panel"
        controls="workspace-bottom-panel"
        onResize={resizePanel}
      />
      <div className="panel__header">
        <div className="panel__tabs" role="tablist" aria-label="Bottom panel views">
          {PANEL_TABS.map((tab, index) => {
            const active = panelTab === tab;
            const count = tab === "problems" ? problemCount : tab === "jobs" ? runningJobs : 0;
            return (
              <button
                ref={(node) => { tabs.current[index] = node; }}
                key={tab}
                type="button"
                className={`panel__tab${active ? " active" : ""}`}
                id={panelTabId(tab)}
                role="tab"
                aria-selected={active}
                aria-controls={panelViewId(tab)}
                tabIndex={active ? 0 : -1}
                onClick={() => setPanelTab(tab)}
                onKeyDown={(event) => {
                  if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
                  event.preventDefault();
                  const next = nextLinearIndex(index, PANEL_TABS.length, event.key as LinearNavigationKey);
                  setPanelTab(PANEL_TABS[next]);
                  tabs.current[next]?.focus();
                }}
              >
                {PANEL_LABELS[tab]}
                {count > 0 && <span className={`panel__badge panel__badge--${tab}`}>{count}</span>}
              </button>
            );
          })}
        </div>
        <button type="button" className="icon-btn" title="Close panel (Ctrl+`)" aria-label="Close panel" onClick={togglePanel}>
          <X size={14} aria-hidden focusable={false} />
        </button>
      </div>
      <div className="panel__body">
        <div id={panelViewId("terminal")} className="panel__view panel__view--terminal" role="tabpanel" aria-labelledby={panelTabId("terminal")} hidden={panelTab !== "terminal"}>
          {/* Load on first use, then keep the terminal and its PTY mounted. */}
          {terminalMounted && (
            <Suspense fallback={<div className="panel__empty" role="status">Loading terminal...</div>}>
              {workspaceTrusted ? <TerminalView /> : <TrustPrompt feature="Terminal" />}
            </Suspense>
          )}
        </div>
        <div id={panelViewId("problems")} className="panel__view" role="tabpanel" aria-labelledby={panelTabId("problems")} hidden={panelTab !== "problems"}>
          {panelTab === "problems" && <ProblemsView />}
        </div>
        <div id={panelViewId("jobs")} className="panel__view" role="tabpanel" aria-labelledby={panelTabId("jobs")} hidden={panelTab !== "jobs"}>
          {panelTab === "jobs" && <JobsView />}
        </div>
      </div>
    </section>
  );
}
