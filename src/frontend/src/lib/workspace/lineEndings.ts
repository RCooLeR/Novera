export type LineEnding = "LF" | "CRLF" | "CR" | "Mixed EOL";

export function lineEnding(content: string): LineEnding | null {
  if (!content.includes("\r")) return content.includes("\n") ? "LF" : null;
  if (!content.includes("\r\n")) return content.includes("\n") ? "Mixed EOL" : "CR";
  return /(?<!\r)\n|\r(?!\n)/.test(content) ? "Mixed EOL" : "CRLF";
}

export function convertLineEnding(content: string, ending: "LF" | "CRLF"): string {
  return content.replace(/\r\n|\r|\n/g, ending === "CRLF" ? "\r\n" : "\n");
}
