// Provider protocol data arrives in structural tool-call fields. Free-form
// content is user-visible by contract; phrase-based filtering would truncate
// legitimate prose/code and make rendering/copying disagree with the response.
export function visibleAssistantContent(content: string): string {
  return content.replace(/\r\n?/g, "\n");
}

function splitCode(content: string, pattern: RegExp) {
  const parts: { text: string; code: boolean }[] = [];
  let offset = 0;
  for (const match of content.matchAll(pattern)) {
    if (match.index > offset) parts.push({ text: content.slice(offset, match.index), code: false });
    parts.push({ text: match[1], code: true });
    offset = match.index + match[0].length;
  }
  if (offset < content.length) parts.push({ text: content.slice(offset), code: false });
  return parts;
}

export const assistantFencedCode = (content: string) =>
  splitCode(content, /```(?:[\w+#.-]+[ \t]*)?\n([\s\S]*?)```/g);

export const assistantInlineCode = (content: string) =>
  splitCode(content, /(?<!`)`([^`\n]+)`(?!`)/g);
