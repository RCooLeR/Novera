import type { editor } from "monaco-editor";
import type { ResolvedTheme } from "../../lib/theme";

interface EditorPalette {
  background: string;
  raised: string;
  border: string;
  edge: string;
  guide: string;
  text: string;
  strong: string;
  accent: string;
  action: string;
  keyword: string;
  string: string;
  function: string;
  type: string;
  number: string;
  comment: string;
  lineNumber: string;
  currentLine: string;
  selection: string;
  inactiveSelection: string;
  findMatch: string;
  addedLine: string;
  removedLine: string;
  added: string;
  removed: string;
}

// Daylight board 32. Monaco's diff decoration backgrounds are translucent
// so a selection or a diagnostic can still be seen over changed lines.
function editorTheme(base: editor.BuiltinTheme, palette: EditorPalette): editor.IStandaloneThemeData {
  const rules = (tokens: string[], color: string) => tokens.map((token) => ({ token, foreground: color.slice(1) }));
  return {
    base,
    inherit: true,
    rules: [
      ...rules(["comment"], palette.comment),
      ...rules(["keyword", "keyword.flow", "keyword.flow.scss", "keyword.json"], palette.keyword),
      ...rules(["string", "string.html", "string.sql", "string.yaml", "string.key.json", "string.value.json"], palette.string),
      ...rules(["number", "number.hex"], palette.number),
      ...rules(["type"], palette.type),
      ...rules(["function", "method"], palette.function),
      ...rules(["identifier", "variable", "delimiter"], palette.text),
    ],
    colors: {
      "editor.background": palette.background,
      "editor.foreground": palette.text,
      "editorLineNumber.foreground": palette.lineNumber,
      "editorLineNumber.activeForeground": palette.strong,
      "editorGutter.background": palette.background,
      "editorCursor.foreground": palette.accent,
      "editor.lineHighlightBackground": palette.currentLine,
      "editor.lineHighlightBorder": "#00000000",
      "editor.selectionBackground": palette.selection,
      "editor.inactiveSelectionBackground": `${palette.inactiveSelection}B3`,
      "editor.selectionHighlightBackground": `${palette.selection}80`,
      "editor.findMatchBackground": palette.findMatch,
      "editor.findMatchForeground": palette.strong,
      "editor.findMatchHighlightBackground": `${palette.findMatch}99`,
      "editorIndentGuide.background1": palette.guide,
      "editorIndentGuide.activeBackground1": palette.edge,
      "editorWidget.background": palette.background,
      "editorWidget.foreground": palette.text,
      "editorWidget.border": palette.border,
      "editorSuggestWidget.selectedBackground": palette.inactiveSelection,
      "editorSuggestWidget.selectedForeground": palette.strong,
      "editorSuggestWidget.highlightForeground": palette.accent,
      "focusBorder": palette.accent,
      "input.background": palette.raised,
      "input.foreground": palette.strong,
      "input.border": palette.border,
      "inputOption.activeBackground": palette.action,
      "inputOption.activeBorder": palette.action,
      "inputOption.activeForeground": "#ffffff",
      "menu.background": palette.background,
      "menu.foreground": palette.text,
      "menu.border": palette.border,
      "menu.selectionBackground": palette.inactiveSelection,
      "menu.selectionForeground": palette.strong,
      "menu.separatorBackground": palette.border,
      "scrollbarSlider.background": `${palette.edge}80`,
      "diffEditor.border": palette.border,
      "diffEditor.insertedLineBackground": `${palette.addedLine}F0`,
      "diffEditor.removedLineBackground": `${palette.removedLine}F0`,
      "diffEditor.insertedTextBackground": `${palette.added}40`,
      "diffEditor.removedTextBackground": `${palette.removed}40`,
      "diffEditorGutter.insertedLineBackground": palette.addedLine,
      "diffEditorGutter.removedLineBackground": palette.removedLine,
      "diffEditorOverview.insertedForeground": palette.added,
      "diffEditorOverview.removedForeground": palette.removed,
    },
  };
}

export const monacoThemes = {
  light: editorTheme("vs", {
    background: "#ffffff",
    raised: "#f8f9fb",
    border: "#d9dee6",
    edge: "#c9ced8",
    guide: "#e6eaf0",
    text: "#1c2430",
    strong: "#0f1722",
    accent: "#0b5fd6",
    action: "#0b5fd6",
    keyword: "#0b5fd6",
    string: "#1a6b2f",
    function: "#7a3e9d",
    type: "#0f6e7a",
    number: "#9a4a00",
    comment: "#5b6675",
    lineNumber: "#6b7686",
    currentLine: "#fff3cd",
    selection: "#cfe0fb",
    inactiveSelection: "#eaf1fd",
    findMatch: "#ffe08a",
    addedLine: "#e6f6ea",
    removedLine: "#fdecea",
    added: "#1a7f37",
    removed: "#b42318",
  }),
  dark: editorTheme("vs-dark", {
    background: "#151b24",
    raised: "#1b232e",
    border: "#2a3442",
    edge: "#3a4452",
    guide: "#222b37",
    text: "#d5dbe4",
    strong: "#f3f6fa",
    accent: "#6ea8ff",
    action: "#1f6feb",
    keyword: "#6ea8ff",
    string: "#6fdc8c",
    function: "#c9a2f2",
    type: "#5fd4e6",
    number: "#f0a45d",
    comment: "#8b97a8",
    lineNumber: "#8591a3",
    currentLine: "#2b2410",
    selection: "#264a7a",
    inactiveSelection: "#1a2a44",
    findMatch: "#5c4a12",
    addedLine: "#12261a",
    removedLine: "#2a1412",
    added: "#3ddc6a",
    removed: "#ff8a80",
  }),
} satisfies Record<ResolvedTheme, editor.IStandaloneThemeData>;
