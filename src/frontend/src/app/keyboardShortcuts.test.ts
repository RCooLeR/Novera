import { expect, it } from "vitest";
import { keyboardShortcutKey } from "./keyboardShortcuts";

it.each([
  ["z", "KeyW", "z"], // AZERTY Undo must never become Close Tab.
  ["w", "KeyZ", "w"],
  ["x", "KeyB", "x"], // Dvorak Cut must never toggle the sidebar.
  ["B", "KeyN", "b"],
  ["s", "KeyS", "s"],
  ["ф", "KeyA", "a"],
  ["ц", "KeyW", "w"],
  ["ע", "KeyG", "g"],
  ["Escape", "Escape", "escape"],
  ["ё", "Backquote", "`"],
])("resolves key %s at position %s as %s", (key, code, expected) => {
  expect(keyboardShortcutKey({ key, code })).toBe(expected);
});
