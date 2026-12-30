// Shared helpers for the result/table grids: CSV export and numeric-aware sort.

function needsApostrophe(v: string): boolean {
  const formula = /^[\t\r\n]|^\s*[=+\-@]/.test(v);
  const number = /^[+-]?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(v);
  return formula && !number;
}

export function toCsv(columns: string[], rows: string[][], nulls?: boolean[][]) {
  let prefixed = 0;
  const csvField = (value: string) => {
    // Count changes while encoding so both actions describe the exact output,
    // including any formula-like headings.
    const protect = needsApostrophe(value);
    if (protect) prefixed++;
    const cell = protect ? "'" + value : value;
    return /[",\n\r]/.test(cell) ? `"${cell.replace(/"/g, '""')}"` : cell;
  };
  const lines = [columns.map(csvField).join(",")];
  rows.forEach((row, i) => {
    lines.push(row.map((value, col) => {
      if (nulls?.[i]?.[col]) return "";
      if (nulls && !value) return '""'; // distinguish empty SQL text from a missing value
      return csvField(value);
    }).join(","));
  });
  const notice = prefixed
    ? `Added an apostrophe to ${prefixed.toLocaleString()} ${prefixed === 1 ? "cell" : "cells"} for spreadsheet safety. `
    : "";
  return { text: lines.join("\n"), notice };
}

export type Sort = { col: number; dir: 1 | -1 } | null;

// Compare decimal strings without converting them to IEEE-754. Keep codes
// with leading zeroes in a separate text group to preserve transitivity.
function decimal(value: string) {
  const match = /^(-?)(0|[1-9]\d*)(?:\.(\d+))?$/.exec(value.trim());
  if (!match) return null;
  const fraction = match[3] ?? "";
  const negative = match[1] === "-" && (match[2] !== "0" || /[1-9]/.test(fraction));
  return { negative, integer: match[2], fraction };
}

function compareDecimals(a: NonNullable<ReturnType<typeof decimal>>, b: NonNullable<ReturnType<typeof decimal>>) {
  if (a.negative !== b.negative) return a.negative ? -1 : 1;
  let cmp = a.integer.length - b.integer.length || a.integer.localeCompare(b.integer);
  for (let i = 0; !cmp && i < Math.max(a.fraction.length, b.fraction.length); i++) {
    cmp = (a.fraction.charCodeAt(i) || 48) - (b.fraction.charCodeAt(i) || 48);
  }
  return a.negative ? -cmp : cmp;
}

// sortIndices returns the row order produced by a sort, so a caller can reorder
// rows AND any parallel array (e.g. a NULL mask) consistently with one permutation.
export function sortIndices(rows: string[][], sort: Sort): number[] {
  const order = rows.map((_, i) => i);
  if (!sort) return order;
  const { col, dir } = sort;
  const numbers = rows.map((row) => decimal(row[col] ?? ""));
  return order.sort((ia, ib) => {
    const av = rows[ia][col] ?? "";
    const bv = rows[ib][col] ?? "";
    const a = numbers[ia];
    const b = numbers[ib];
    if (a && b) return compareDecimals(a, b) * dir;
    if (a || b) return (a ? 1 : -1) * dir;
    return av.localeCompare(bv) * dir;
  });
}

export function sortRows(rows: string[][], sort: Sort): string[][] {
  if (!sort) return rows;
  return sortIndices(rows, sort).map((i) => rows[i]);
}

// Cycle a column header: none → asc → desc → none.
export function nextSort(prev: Sort, col: number): Sort {
  if (!prev || prev.col !== col) return { col, dir: 1 };
  if (prev.dir === 1) return { col, dir: -1 };
  return null;
}

export function sortIndicator(sort: Sort, col: number): string {
  if (!sort || sort.col !== col) return "";
  return sort.dir === 1 ? " ▲" : " ▼";
}
