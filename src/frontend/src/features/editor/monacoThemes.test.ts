import { expect, it } from "vitest";
import { monacoThemes } from "./monacoThemes";

it.each([
  { mode: "light", base: "vs", syntax: ["0b5fd6", "1a6b2f", "7a3e9d", "0f6e7a", "9a4a00", "5b6675"], selection: "#cfe0fb", match: "#ffe08a", added: "#e6f6ea", removed: "#fdecea" },
  { mode: "dark", base: "vs-dark", syntax: ["6ea8ff", "6fdc8c", "c9a2f2", "5fd4e6", "f0a45d", "8b97a8"], selection: "#264a7a", match: "#5c4a12", added: "#12261a", removed: "#2a1412" },
] as const)("uses Daylight board 32 colors in the $mode editor", ({ mode, base, syntax, selection, match, added, removed }) => {
  const theme = monacoThemes[mode];
  expect(theme.base).toBe(base);
  const styles = new Map(theme.rules.map((rule) => [rule.token, rule.foreground]));
  expect(["keyword", "string", "function", "type", "number", "comment"].map((token) => styles.get(token))).toEqual(syntax);
  expect(theme.colors["editor.selectionBackground"]).toBe(selection);
  expect(theme.colors["editor.findMatchBackground"]).toBe(match);
  expect(theme.colors["diffEditor.insertedLineBackground"]).toBe(`${added}F0`);
  expect(theme.colors["diffEditor.removedLineBackground"]).toBe(`${removed}F0`);
});
