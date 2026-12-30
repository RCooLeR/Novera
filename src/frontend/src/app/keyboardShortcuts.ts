// Prefer the letter produced by the active layout. Physical keys remain a
// fallback for layouts whose letters do not have Latin shortcut names.
export function keyboardShortcutKey(event: Pick<KeyboardEvent, "key" | "code">): string {
  if (/^[a-z]$/iu.test(event.key)) return event.key.toLowerCase();
  if (/^Key[A-Z]$/u.test(event.code)) return event.code.slice(3).toLowerCase();
  return event.code === "Backquote" ? "`" : event.key.toLowerCase();
}
