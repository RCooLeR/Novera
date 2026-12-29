export type ResourceKind = "file" | "diff" | "db" | "table";

export interface ResourceDescriptor {
  path: string;
  rel?: string;
  kind: ResourceKind;
  binary: boolean;
  tooLarge: boolean;
  recovery?: { originalPath: string };
}

export interface ResourceCapabilities<T extends ResourceDescriptor = ResourceDescriptor> {
  resource: T | null;
  kind: ResourceKind | null;
  /** A backend-addressable, workspace-relative file path. */
  path: string | null;
  realFile: boolean;
  editable: boolean;
  csv: boolean;
  dump: boolean;
  diff: boolean;
  database: boolean;
  table: boolean;
  largeFile: boolean;
  binary: boolean;
}

export interface ResourceCommandEligibility {
  save: boolean;
  formatDocument: boolean;
  inferCsvSchema: boolean;
  csvToSql: boolean;
  analyzeDump: boolean;
  cleanDump: boolean;
  dataTools: boolean;
  saveArtifact: boolean;
}

function isWorkspaceRelativeFilePath(path: string): boolean {
  if (!path || path.includes("\0") || path.includes(":")) return false;
  const normalized = path.replace(/\\/g, "/");
  if (normalized.startsWith("/") || normalized.endsWith("/") || /^[a-zA-Z]:/.test(normalized)) return false;
  const segments = normalized.split("/");
  return segments.every((segment) => segment !== "" && segment !== "." && segment !== "..");
}

/**
 * Describe what the active tab represents before exposing commands that call
 * workspace file APIs. A display key alone is never evidence that a resource
 * is a file: diff, database, and table tabs all use synthetic/path-like keys.
 */
export function resourceCapabilities<T extends ResourceDescriptor>(
  resource: T | null | undefined,
): ResourceCapabilities<T> {
  const item = resource ?? null;
  const realFile = item?.kind === "file" && isWorkspaceRelativeFilePath(item.path);
  // The table grid has its own display key. Only its backend file reference
  // may be used for CSV operations, never for a normal editor save.
  const tableSource = item?.kind === "table" && !item.binary && item.rel &&
    isWorkspaceRelativeFilePath(item.rel) && /\.(csv|tsv)$/i.test(item.rel) ? item.rel : null;
  const path = realFile ? item.path : tableSource;
  const binary = realFile && item.binary;
  const largeFile = realFile && item.tooLarge;
  const dataFile = realFile && !binary;

  return {
    resource: item,
    kind: item?.kind ?? null,
    path,
    realFile,
    editable: realFile && !binary && !largeFile || item?.kind === "file" && Boolean(item.recovery),
    csv: tableSource !== null || dataFile && /\.(csv|tsv)$/i.test(path ?? ""),
    dump: dataFile && /\.(sql|dump)$/i.test(path ?? ""),
    diff: item?.kind === "diff",
    database: item?.kind === "db",
    table: item?.kind === "table",
    largeFile,
    binary,
  };
}

export function activeResourceCapabilities<T extends ResourceDescriptor>(
  resources: readonly T[],
  activePath: string | null,
): ResourceCapabilities<T> {
  return resourceCapabilities(activePath ? resources.find((resource) => resource.path === activePath) : null);
}

/** One command policy shared by the application menu and its unit tests. */
export function resourceCommandEligibility(
  resource: ResourceCapabilities,
  toolBusy: boolean,
): ResourceCommandEligibility {
  return {
    save: resource.editable && resource.realFile,
    formatDocument: resource.editable,
    inferCsvSchema: resource.csv && !toolBusy,
    csvToSql: resource.csv && !toolBusy,
    analyzeDump: resource.dump && !toolBusy,
    cleanDump: resource.dump && !toolBusy,
    dataTools: resource.csv || resource.dump ||
      (resource.realFile && !resource.binary && /\.(txt|text)$/i.test(resource.path ?? "")),
    saveArtifact: resource.realFile,
  };
}
