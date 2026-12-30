import { lazy, Suspense, useEffect, useState, type ReactNode } from "react";
import { Files } from "lucide-react";
import RecoveryBoundary from "../../components/RecoveryBoundary";
import { useStore } from "../../state/store";
import { editorModelPath, isTextEditorTab, type EditorModels } from "./editorModels";
// BigFileView and DbQueryView are imported by file, not through their feature
// index: those indexes are part of the startup graph, so going through them
// would pull both views out of this lazily loaded chunk into the entry.
import BigFileView from "../bigfile/viewer/BigFileView";
import DbQueryView from "../db/DbQueryView";
import { TableView } from "../table";

// This module deliberately contains no Monaco imports. Text and diff tabs are
// the only routes that request the heavyweight editor chunk.
const MonacoEditorPane = lazy(() => import("./EditorPane"));

export default function EditorPaneRouter() {
  const tabs = useStore((state) => state.tabs);
  const activePath = useStore((state) => state.activePath);
  const root = useStore((state) => state.root);
  const setView = useStore((state) => state.setView);
  const workspaceInstanceId = useStore((state) => state.workspaceInstanceId);
  const [models] = useState<EditorModels>(() => new Map());
  const tab = tabs.find((item) => item.path === activePath) ?? null;
  const largeTabs = tabs.filter((item) => item.kind === "file" && (item.tooLarge || item.binary));
  const activeIsLarge = !!tab && tab.kind === "file" && (tab.tooLarge || tab.binary);

  // The router outlives the text editor when a table, diff or query is active.
  // Dispose only models owned here, after the editor has detached from them.
  useEffect(() => {
    const openPaths = new Set(tabs.filter(isTextEditorTab).map((item) => editorModelPath(workspaceInstanceId, item)));
    for (const [path, { model }] of models) {
      if (openPaths.has(path)) continue;
      models.delete(path);
      model.dispose();
    }
  }, [models, tabs, workspaceInstanceId]);

  useEffect(() => () => {
    for (const { model } of models.values()) model.dispose();
    models.clear();
  }, [models]);

  let activePane: ReactNode;
  if (!tab) {
    activePane = (
      <div className="editor-placeholder">
        <div className="workspace-dock__empty">
          <Files size={28} strokeWidth={1.5} aria-hidden="true" />
          <p>Select a file from <button type="button" aria-label="Open Files" onClick={() => setView("explorer")}>Files</button> to start editing</p>
        </div>
      </div>
    );
  } else if (tab.kind === "db" && tab.connId) {
    activePane = <DbQueryView key={tab.connId} connId={tab.connId} />;
  } else if (tab.kind === "table" && tab.rel) {
    activePane = <TableView key={tab.rel} rel={tab.rel} sourceVersion={tab.sourceVersion} />;
  } else if (tab.kind === "diff" && tab.binary) {
    activePane = <div className="editor-placeholder">{tab.name} is binary — diff not shown.</div>;
  } else if (activeIsLarge) {
    activePane = null;
  } else {
    activePane = (
      <Suspense fallback={<div className="editor-placeholder" role="status">Loading text editor…</div>}>
        <MonacoEditorPane tab={tab} workspaceInstanceId={workspaceInstanceId} models={models} />
      </Suspense>
    );
  }

  return (
    <>
      {largeTabs.map((largeTab) => {
        const active = largeTab.path === tab?.path;
        const absolutePath = root ? `${root}/${largeTab.path}` : largeTab.path;
        return (
          <div key={largeTab.instanceId} hidden={!active} style={active ? { display: "contents" } : undefined}>
            <BigFileView
              active={active}
              abs={absolutePath}
              name={largeTab.name}
              tabPath={largeTab.path}
              binaryHint={largeTab.binary}
              sourceVersion={largeTab.sourceVersion}
              staleOnDisk={largeTab.staleOnDisk}
            />
          </div>
        );
      })}
      {!activeIsLarge && (
        <RecoveryBoundary label="editor" resetKey={tab?.instanceId}>
          {activePane}
        </RecoveryBoundary>
      )}
    </>
  );
}
