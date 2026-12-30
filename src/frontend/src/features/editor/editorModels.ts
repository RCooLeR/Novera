import type { editor } from "monaco-editor";
import type { Tab } from "../../state/store";
import type { lineEnding } from "../../lib/workspace/lineEndings";

export interface EditorModelEntry {
  model: editor.ITextModel;
  viewState: editor.ICodeEditorViewState | null;
  content: string;
  sourceVersion?: number;
  ending: ReturnType<typeof lineEnding>;
}

export type EditorModels = Map<string, EditorModelEntry>;

export function isTextEditorTab(tab: Tab): boolean {
  return tab.kind === "file" && !tab.binary && !tab.tooLarge;
}

export function editorModelPath(workspaceInstanceId: number, tab: Tab): string {
  const path = tab.path.split("/").map(encodeURIComponent).join("/");
  return `file:///novera/${workspaceInstanceId}/${tab.instanceId}/${path}`;
}
