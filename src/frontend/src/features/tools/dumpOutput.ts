export function dumpTableOutputPath(rel: string, table: string, extension: "sql" | "csv"): string {
  const folder = rel.slice(0, rel.lastIndexOf("/") + 1);
  // Match the split tool's filename rule. The original table name still
  // identifies the table in the dump, even when it contains path characters.
  const sanitized = table.replace(/[^a-zA-Z0-9_.-]/gu, "_");
  const name = sanitized === "" || sanitized === "." || sanitized === ".." ? "table" : sanitized;
  return `${folder}${name}.${extension}`;
}

export function dumpOutputPath(rel: string, kind: "split" | "clean"): string {
  const folder = rel.slice(0, rel.lastIndexOf("/") + 1);
  const name = rel.slice(folder.length).replace(/\.[^.]+$/, "");
  return `${folder}${name}${kind === "split" ? "-tables" : "-clean.sql"}`;
}
