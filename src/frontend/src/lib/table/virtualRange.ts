// Chromium clamps layout dimensions at about 33.5 million CSS pixels. Scale
// only the scroll travel, keeping real cells and the header at measured size.
const MAX_HEIGHT = 26_000_000;

export function virtualRange(total: number, scrollTop: number, viewportHeight: number, rowHeight: number, overscan: number, headerHeight = 0) {
  const bodyHeight = Math.max(0, viewportHeight - headerHeight);
  const logicalHeight = total * rowHeight;
  const height = Math.min(MAX_HEIGHT, logicalHeight);
  const maxScroll = Math.max(0, height - bodyHeight);
  const top = Math.max(0, Math.min(scrollTop, maxScroll));
  const logicalTop = logicalHeight > height && maxScroll ? top / maxScroll * (logicalHeight - bodyHeight) : top;
  const start = Math.max(0, Math.floor(logicalTop / rowHeight) - overscan);
  const end = Math.min(total, Math.ceil((logicalTop + bodyHeight) / rowHeight) + overscan);
  const spare = Math.max(0, height - (end - start) * rowHeight);
  const topPad = Math.min(spare, Math.max(0, top - (logicalTop - start * rowHeight)));
  return { start, end, top, topPad, bottomPad: spare - topPad };
}
