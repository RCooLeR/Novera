export function terminalPasteText(text: string): { text: string; removedControls: boolean; needsReview: boolean } {
  // Keep typing whitespace, but remove terminal controls including embedded
  // bracketed-paste terminators before xterm adds its own framing.
  const clean = text.replace(/\p{Cc}/gu, (character) => /[\t\r\n]/u.test(character) ? character : "");
  return { text: clean, removedControls: clean !== text, needsReview: clean !== text || /[\r\n]/u.test(clean) };
}

export function terminalLinkURL(uri: string): string | null {
  try {
    const url = new URL(uri);
    if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) return null;
    return url.href;
  } catch {
    return null;
  }
}
