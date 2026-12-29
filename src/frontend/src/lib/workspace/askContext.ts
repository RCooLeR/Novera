import type { Tab } from "../../state/storeTypes";

export const ASK_CONTEXT_LIMIT = 24_000;

export function canAttach(tab: Tab | undefined): tab is Tab {
  return !!tab && tab.kind === "file" && !tab.binary && !tab.tooLarge && !!tab.content;
}

export function askContext(tab: Tab): string {
  // Don't split a surrogate pair at the attachment boundary.
  const last = tab.content.charCodeAt(ASK_CONTEXT_LIMIT - 1);
  const end = last >= 0xd800 && last <= 0xdbff ? ASK_CONTEXT_LIMIT - 1 : ASK_CONTEXT_LIMIT;
  return tab.content.slice(0, end);
}
