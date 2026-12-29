// A tiny module-level handle to the active Monaco editor so commands outside the
// editor component (command palette, menu) can act on it — e.g. Format Document.
import type { OnMount } from "@monaco-editor/react";

type Ed = Parameters<OnMount>[0];

let current: { editor: Ed; workspaceInstanceId: number; tabInstanceId: number } | null = null;

export function setActiveEditor(owner: typeof current) {
  current = owner;
}

export function runEditorCommand(command: string, target: HTMLElement): boolean {
  const ed = current?.editor;
  if (!ed?.getDomNode()?.contains(target)) return false;
  ed.focus();
  ed.trigger("menu", command, null);
  return true;
}

export async function runActiveEditorAction(actionId: string): Promise<boolean> {
  const ed = current?.editor;
  if (!ed) return false;
  try {
    ed.focus();
    const action = ed.getAction(actionId);
    if (!action?.isSupported()) return false;
    await action.run();
    return true;
  } catch {
    // The editor may have been disposed between capture and run (e.g. the tab
    // closed) — the optional-chaining only guarded a null handle, not a disposed
    // one. Swallow rather than surfacing an unhandled rejection.
    return false;
  }
}

export async function formatEditorForSave(
  workspaceInstanceId: number,
  tabInstanceId: number,
  content: string,
  language: string,
  tabSize: number,
  ending: "LF" | "CRLF",
): Promise<string | undefined> {
  const owner = current;
  if (owner?.workspaceInstanceId === workspaceInstanceId && owner.tabInstanceId === tabInstanceId) {
    const action = owner.editor.getAction("editor.action.formatDocument");
    if (action?.isSupported()) await action.run();
    return;
  }
  const { formatText } = await import("./formatText");
  return formatText(content, language, tabSize, ending);
}

export async function formatActiveDocument(): Promise<boolean> {
  return runActiveEditorAction("editor.action.formatDocument");
}
