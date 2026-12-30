import type { Tab } from "../../state/storeTypes";
import { lineEnding, type LineEnding } from "../../lib/workspace/lineEndings";

// Immutable tab identity invalidates the hint after disk reloads or other edits.
// Weak keys do not retain closed tabs or their document text.
const endings = new WeakMap<Tab, LineEnding | null>();
export function rememberBufferLineEnding(tab: Tab, ending: LineEnding | null) {
  endings.set(tab, ending);
}
export function bufferLineEnding(tab: Tab): LineEnding | null {
  if (!endings.has(tab)) endings.set(tab, lineEnding(tab.content));
  return endings.get(tab)!;
}
