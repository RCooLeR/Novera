export const ROW_HEIGHT = 18;
const MAX_ROWS = 8192;
const MAX_SOURCE_BYTES = 8 * 1024 * 1024;
const OVERSCAN = 12;

export type ViewerRow = {
  gutter: string;
  off: number;
  text: string;
  approximate?: boolean;
  continuation?: boolean;
  matchFrom?: number;
  matchTo?: number;
};

// Limit both the number of ordinary rows and the source span of giant rows.
// Windows always end at an exact byte boundary, even inside a long line.
export function mergeViewerRows(
  existing: ViewerRow[], incoming: ViewerRow[], nextByte: number, prepend: boolean,
) {
  const rows = prepend ? [...incoming, ...existing] : [...existing, ...incoming];
  let start = 0;
  let end = rows.length;
  while (end - start > MAX_ROWS || (end - start > 1 && nextByte - rows[start].off > MAX_SOURCE_BYTES)) {
    if (prepend) nextByte = rows[--end].off;
    else start++;
  }
  return {
    rows: rows.slice(start, end),
    nextByte,
    removedTop: start,
    removedBottom: rows.length - end,
  };
}

export function viewportRow(top: number, count: number, atBof: boolean): number {
  const row = Math.floor((top - 4) / ROW_HEIGHT) - (atBof ? 0 : 1);
  return Math.max(0, Math.min(row, count - 1));
}

// A very tall pane of huge rows may never overflow. Leave paging to the
// explicit controls before automatic filling can start evicting older pages.
export function canFillViewport(rows: ViewerRow[]): boolean {
  return rows.length > 0 && rows.length < MAX_ROWS / 2 &&
    rows[rows.length - 1].off - rows[0].off < MAX_SOURCE_BYTES / 2;
}

export function visibleRange(top: number, height: number, count: number, atBof: boolean) {
  const row = viewportRow(top, count, atBof);
  const first = Math.max(0, row - OVERSCAN);
  const end = Math.min(count, row + Math.ceil(height / ROW_HEIGHT) + OVERSCAN + 1);
  return { first, end };
}
