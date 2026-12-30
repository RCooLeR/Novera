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

export function assistantFencedCode(content: string) {
  const parts: { text: string; code: boolean }[] = [];
  const lines = content.split(/(?<=\n)/);
  let prose = "";
  let code = "";
  let fence = 0;
  for (const line of lines) {
    if (!fence) {
      const opening = /^ {0,3}(`{3,})[^`\n]*\n?$/.exec(line);
      if (opening) {
        if (prose) parts.push({ text: prose, code: false });
        prose = "";
        fence = opening[1].length;
      } else prose += line;
    } else if ((/^ {0,3}(`{3,})[ \t]*\n?$/.exec(line)?.[1].length ?? 0) >= fence) {
      parts.push({ text: code, code: true });
      code = "";
      fence = 0;
      if (line.endsWith("\n")) prose = "\n";
    } else code += line;
  }
  if (fence) parts.push({ text: code, code: true });
  else if (prose) parts.push({ text: prose, code: false });
  return parts;
}

export const assistantInlineCode = (content: string) =>
  splitCode(content, /(?<!`)`([^`\n]+)`(?!`)/g);
