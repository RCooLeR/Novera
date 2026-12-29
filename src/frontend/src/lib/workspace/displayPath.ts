// Display workspace paths with the root's separator and preserve whitespace.
export function displayPath(root: string, rel: string): string {
  if (!root) return rel;
  if (/^(?:[a-z]:[\\/]|\\\\)/i.test(root)) {
    return `${root.replace(/[\\/]$/, "")}\\${rel.replaceAll("/", "\\")}`;
  }
  return `${root.replace(/\/$/, "")}/${rel}`;
}
