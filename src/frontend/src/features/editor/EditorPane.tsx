import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { DiffEditor, Editor } from "@monaco-editor/react";
import type { BeforeMount, OnMount } from "@monaco-editor/react";
import { monaco } from "./monaco";
import { useStore, type Tab } from "../../state/store";
import { installEditorSaveAction } from "./editorSaveAction";
import { setActiveEditor } from "./editorBridge";
import { editorModelPath, isTextEditorTab, type EditorModelEntry, type EditorModels } from "./editorModels";
import ConfirmModal from "../../components/ConfirmModal";
import { useResolvedTheme } from "../../hooks/useResolvedTheme";
import { convertLineEnding, lineEnding } from "../../lib/workspace/lineEndings";

const MONO = "Cascadia Code, JetBrains Mono, Consolas, monospace";

type EditorInstance = Parameters<OnMount>[0];

function setModelLineEnding(model: NonNullable<ReturnType<EditorInstance["getModel"]>>, ending: "LF" | "CRLF") {
  if (model.getEOL() !== (ending === "CRLF" ? "\r\n" : "\n")) {
    model.pushEOL(ending === "CRLF" ? monaco.editor.EndOfLineSequence.CRLF : monaco.editor.EndOfLineSequence.LF);
  }
}

function applyReveal(ed: EditorInstance, line: number, column: number) {
  ed.revealLineInCenter(line);
  ed.setPosition({ lineNumber: line, column: Math.max(column, 1) });
  ed.focus();
}

function knownLineEnding(entry: EditorModelEntry | undefined, content: string) {
  return entry?.content === content ? entry.ending : lineEnding(content);
}

export default function EditorPane({ tab, workspaceInstanceId, models }: {
  tab: Tab;
  workspaceInstanceId: number;
  models: EditorModels;
}) {
  const theme = `novera-${useResolvedTheme()}`;
  const recreateMissingTab = useStore((s) => s.recreateMissingTab);
  const overwriteStaleTab = useStore((s) => s.overwriteStaleTab);
  const reloadTab = useStore((s) => s.reloadTab);
  const requestSaveCopy = useStore((s) => s.requestSaveCopy);
  const openDiskDiff = useStore((s) => s.openDiskDiff);
  const workspaceTransitioning = useStore((s) => s.workspaceTransitioning);
  const settings = useStore((s) => s.settings);
  const pendingReveal = useStore((s) => s.pendingReveal);
  const clearReveal = useStore((s) => s.clearReveal);
  const editorRef = useRef<EditorInstance | null>(null);
  const applyingStoreText = useRef(false);
  const saveAction = useRef<{ dispose: () => void } | null>(null);
  const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
  const [conflictAction, setConflictAction] = useState<"reload" | "overwrite" | null>(null);
  const modelPath = editorModelPath(workspaceInstanceId, tab);
  const ending = useMemo(() => knownLineEnding(models.get(modelPath), tab.content), [modelPath, models, tab.content]);
  const savedEnding = useMemo(() => lineEnding(tab.savedContent), [tab.savedContent]);
  const needsEndingChoice = ending === "Mixed EOL" || ending === "CR";

  const syncModel = (editor: EditorInstance, entry: EditorModelEntry, content: string, sourceEnding: typeof ending, savedEnding: typeof ending) => {
    applyingStoreText.current = true;
    try {
      const mixed = sourceEnding === "Mixed EOL" || sourceEnding === "CR";
      if (!mixed) setModelLineEnding(entry.model, (sourceEnding ?? savedEnding) === "CRLF" ? "CRLF" : "LF");
      if (entry.content !== content) {
        if (entry.sourceVersion !== tab.sourceVersion || editor.getOption(monaco.editor.EditorOption.readOnly)) {
          // Clean external snapshots replace the undo baseline. Keeping every
          // previous version of a growing file would retain unbounded text.
          const view = editor.saveViewState();
          editor.setValue(content);
          if (view) editor.restoreViewState(view);
        }
        else {
          editor.pushUndoStop();
          editor.executeEdits("novera", [{ range: entry.model.getFullModelRange(), text: content, forceMoveMarkers: true }]);
          editor.pushUndoStop();
        }
        entry.content = content;
        entry.ending = sourceEnding;
      }
      entry.sourceVersion = tab.sourceVersion;
    } finally {
      applyingStoreText.current = false;
    }
  };

  useEffect(() => {
    setConflictAction(null);
  }, [modelPath]);

  // Capture the view while the old editor still has its model attached.
  useLayoutEffect(
    () => () => {
      const entry = models.get(modelPath);
      const editor = editorRef.current;
      if (entry && editor?.getModel() === entry.model) entry.viewState = editor.saveViewState();
      saveAction.current?.dispose();
      saveAction.current = null;
      setActiveEditor(null);
      editorRef.current = null;
    },
    [modelPath, models],
  );

  // Reveal a line/column when search (or anything) requests it on the active file.
  useEffect(() => {
    if (!pendingReveal || !isTextEditorTab(tab) || pendingReveal.path !== tab.path) return;
    const ed = editorRef.current;
    if (!ed || ed.getModel() !== models.get(modelPath)?.model) return;
    const { line, column } = pendingReveal;
    const id = setTimeout(() => {
      applyReveal(ed, line, column);
      clearReveal();
    }, 0);
    return () => clearTimeout(id);
  }, [pendingReveal, tab, clearReveal, modelPath, models]);

  useLayoutEffect(() => {
    const editor = editorRef.current;
    const entry = models.get(modelPath);
    if (editor && entry && editor.getModel() === entry.model) syncModel(editor, entry, tab.content, ending, savedEnding);
  }, [modelPath, models, tab.content, ending, savedEnding, workspaceTransitioning]);

  if (tab.kind === "diff") {
    return (
      <DiffEditor
        theme={theme}
        language={tab.language}
        original={tab.diffOld ?? ""}
        modified={tab.diffNew ?? ""}
        options={{
          readOnly: true,
          renderSideBySide: true,
          automaticLayout: true,
          fontFamily: MONO,
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
        }}
      />
    );
  }

  const currentTab = (state: ReturnType<typeof useStore.getState>) =>
    state.workspaceInstanceId === workspaceInstanceId
      ? state.tabs.find((item) => item.instanceId === tab.instanceId && item.path === tab.path && isTextEditorTab(item))
      : undefined;

  const beforeMount: BeforeMount = () => {
    if (models.has(modelPath)) return;
    const current = currentTab(useStore.getState()) ?? tab;
    const model = monaco.editor.createModel(current.content, current.language, monaco.Uri.parse(modelPath));
    models.set(modelPath, { model, viewState: null, content: current.content, sourceVersion: current.sourceVersion, ending: lineEnding(current.content) });
  };

  const onMount: OnMount = (editor) => {
    const state = useStore.getState();
    const current = currentTab(state);
    const entry = models.get(modelPath);
    if (!current || state.activePath !== tab.path || !entry || editor.getModel() !== entry.model) return;

    // The wrapper reuses existing models without applying the initial value.
    // A reload may have updated the store while this tab was out of view.
    const currentEnding = knownLineEnding(entry, current.content);
    syncModel(editor, entry, current.content, currentEnding, currentEnding === null ? lineEnding(current.savedContent) : null);
    if (entry.viewState) editor.restoreViewState(entry.viewState);

    editorRef.current = editor;
    setActiveEditor({ editor, workspaceInstanceId, tabInstanceId: tab.instanceId });
    saveAction.current?.dispose();
    saveAction.current = installEditorSaveAction(editor, workspaceInstanceId, tab.instanceId, tab.path);
    const pr = state.pendingReveal;
    if (pr?.path === tab.path) {
      applyReveal(editor, pr.line, pr.column);
      state.clearReveal();
    }
  };

  return (
    <div className="editorwrap">
      {workspaceTransitioning && <div className="disk-banner" role="status">Changing workspaces…</div>}
      {tab.recovery && <div className="disk-banner">
        <span>Recovered draft from <bdi>{tab.recovery.originalPath}</bdi>. Save it to a new file.</span>
        <button type="button" className="btn" disabled={workspaceTransitioning} onClick={() => requestSaveCopy("as", tab.path)}>Save As…</button>
      </div>}
      {needsEndingChoice && (
        <div className="disk-banner" role="status">
          <span>Choose line endings before editing this file. The change stays in your draft until you save.</span>
          <button type="button" className="btn" disabled={workspaceTransitioning} onClick={() => useStore.getState().updateContent(tab.path, convertLineEnding(tab.content, "LF"))}>Use LF</button>
          <button type="button" className="btn" disabled={workspaceTransitioning} onClick={() => useStore.getState().updateContent(tab.path, convertLineEnding(tab.content, "CRLF"))}>Use CRLF</button>
        </div>
      )}
      {tab.staleOnDisk && (
        <div className="disk-banner">
          <span>{tab.missingOnDisk ? "The file was removed. Your editor version is unsaved until it is recreated or saved elsewhere." : "The disk version changed or is unavailable. Your editor version is preserved."}</span>
          {tab.missingOnDisk && <button className="btn" disabled={workspaceTransitioning} onClick={() => void recreateMissingTab(tab.path)}>
            Recreate file
          </button>}
          <button className="btn" onClick={() => void openDiskDiff(tab.path)} disabled={workspaceTransitioning || !tab.staleRevision}>
            Compare…
          </button>
          <button className="btn" onClick={() => requestSaveCopy("copy", tab.path)} disabled={workspaceTransitioning}>
            Save Copy…
          </button>
          <button className="btn" onClick={() => setConflictAction("reload")}>
            Reload Disk…
          </button>
          <button className="btn btn--danger" disabled={!tab.staleRevision} onClick={() => setConflictAction("overwrite")}>
            Overwrite Disk…
          </button>
        </div>
      )}
      {conflictAction && (
        <ConfirmModal
          title={conflictAction === "reload" ? "Reload disk version?" : "Overwrite disk version?"}
          body={
            conflictAction === "reload"
              ? "This discards the unsaved editor version. Save a copy first if you may need it."
              : "This replaces only the exact external revision Novera observed. If the file changed again, the overwrite will be refused."
          }
          confirmLabel={conflictAction === "reload" ? "Discard Mine & Reload" : "Overwrite Observed Version"}
          danger
          onConfirm={() => {
            const action = conflictAction;
            setConflictAction(null);
            if (action === "reload") void reloadTab(tab.path);
            else void overwriteStaleTab(tab.path);
          }}
          onCancel={() => setConflictAction(null)}
        />
      )}
      <div className="editorwrap__editor">
        <Editor
          key={modelPath}
          theme={theme}
          path={modelPath}
          language={tab.language}
          keepCurrentModel
          saveViewState={false}
          beforeMount={beforeMount}
          onChange={(value) => {
            const state = useStore.getState();
            const current = currentTab(state);
            const entry = models.get(modelPath);
            if (applyingStoreText.current || !entry || !current) return;
            entry.content = value ?? "";
            entry.ending = entry.model.getLineCount() > 1 ? (entry.model.getEOL() === "\r\n" ? "CRLF" : "LF") : null;
            if (needsEndingChoice || state.workspaceTransitioning || current.sourceVersion !== tab.sourceVersion) return;
            state.updateContent(tab.path, entry.content, entry.ending);
          }}
          onMount={onMount}
          options={{
            readOnly: workspaceTransitioning || needsEndingChoice,
            fontSize: settings?.editor.fontSize ?? 13,
            tabSize: settings?.editor.tabSize ?? 4,
            insertSpaces: true,
            wordWrap: settings?.editor.wordWrap ? "on" : "off",
            minimap: { enabled: settings?.editor.minimap ?? true, renderCharacters: false },
            fontFamily: MONO,
            fontLigatures: true,
            smoothScrolling: !reducedMotion,
            cursorSmoothCaretAnimation: reducedMotion ? "off" : "on",
            cursorBlinking: reducedMotion ? "solid" : "smooth",
            automaticLayout: true,
            scrollBeyondLastLine: false,
            renderWhitespace: "selection",
            renderLineHighlight: "all",
            bracketPairColorization: { enabled: true },
            guides: { bracketPairs: true, indentation: true },
            stickyScroll: { enabled: true },
            linkedEditing: true,
            formatOnPaste: true,
            suggestSelection: "first",
            "semanticHighlighting.enabled": true,
            scrollbar: { verticalScrollbarSize: 11, horizontalScrollbarSize: 11 },
            padding: { top: 10 },
          }}
        />
      </div>
    </div>
  );
}
