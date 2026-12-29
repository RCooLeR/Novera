import { describe, expect, it } from "vitest";
import { mergeViewerRows, viewportRow, visibleRange } from "./viewportRows";

const row = (off: number) => ({ off, gutter: String(off), text: "text" });

describe("bounded large-file viewport", () => {
  it("limits the retained source span on giant lines in both directions", () => {
    const step = 64 * 1024;
    const rows = Array.from({ length: 128 }, (_, i) => row(i * step));
    const next = mergeViewerRows(rows, [row(128 * step)], 129 * step, false);
    expect(next.removedTop).toBe(1);
    expect(next.rows[0].off).toBe(step);
    const previous = mergeViewerRows(next.rows, [row(0)], next.nextByte, true);
    expect(previous.rows).toEqual(rows);
    expect(previous.nextByte).toBe(128 * step);
    expect(previous.removedBottom).toBe(1);
  });

  it("keeps only the visible rows and a small margin mounted", () => {
    const { first, end } = visibleRange(18004, 720, 8000, true);
    expect(first).toBeLessThan(1000);
    expect(end).toBeGreaterThan(1040);
    expect(end - first).toBeLessThan(70);
    expect(viewportRow(18004, 8000, false)).toBe(999);
    expect(viewportRow(0, 0, false)).toBe(0);
  });
});
