import { monaco } from "./monaco";

export async function formatText(content: string, language: string, tabSize: number, ending: "LF" | "CRLF"): Promise<string> {
  // The temporary editor owns an isolated model. Formatting cannot change the
  // active tab, focus or the undo history of an editor the user can open.
  const model = monaco.editor.createModel(content, language);
  try {
    model.updateOptions({ tabSize, insertSpaces: true });
    model.setEOL(ending === "CRLF" ? monaco.editor.EndOfLineSequence.CRLF : monaco.editor.EndOfLineSequence.LF);
    const editor = monaco.editor.create(document.createElement("div"), {
      model,
      dimension: { width: 1, height: 1 },
      minimap: { enabled: false },
    });
    try {
      const action = editor.getAction("editor.action.formatDocument");
      if (!action?.isSupported()) return content;
      await action.run();
      return model.getValue();
    } finally {
      editor.dispose();
    }
  } finally {
    model.dispose();
  }
}
