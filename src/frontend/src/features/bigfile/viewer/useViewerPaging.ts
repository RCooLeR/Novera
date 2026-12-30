import { useCallback, useEffect, useLayoutEffect, useRef, useState, type SetStateAction } from "react";
import { BigFile, errMessage } from "../../../api/services";
import { mergeViewerRows, ROW_HEIGHT, viewportRow } from "./viewportRows";
import type { ViewerRow as Row } from "./viewportRows";
import { LatestRequest } from "../../../lib/async/latestRequest";
import {
  normalizeBigFileHexWindow,
  normalizeBigFileTextWindow,
  requireAdjacentPreviousTextWindow,
} from "./bigFileNavigation";
import type { BigFileTextWindow } from "./bigFileNavigation";

export const WINDOW_BYTES = 64 * 1024;
export type ViewerNote = (message: SetStateAction<string>, kind?: "error") => void;
const HEX_BYTES = 64 * 1024;
const EDGE_PX = 700; // distance from an edge that triggers a page load
const PREV_LOOKBACK = WINDOW_BYTES;

export type Mode = "text" | "hex";
type Loaded = { rows: Row[]; nextByte: number; atBof: boolean; atEof: boolean; approx: boolean };
type ScrollOperation = { kind: "delta" | "top" | "bottom"; value: number; rows?: Row[] };

// ---- window → rows ----
export const textRows = (w: BigFileTextWindow): Row[] => {
  const lines = w.lineOffsets.length ? w.text.split("\n") : [];
  // Until the first sparse anchor exists the host falls back to one, even
  // for a jump far into a file. Keep the exact byte offsets in that case.
  const unindexed = w.approx && w.startByte > 0 && w.lineNumbers[0] === 1;
  return lines.map((text, i) => ({
    gutter: unindexed ? "" : String(w.lineNumbers[i]),
    off: w.lineOffsets[i],
    text,
    approximate: w.approx,
    continuation: i === 0 && w.continuesLine,
  }));
};

export const loadText = async (id: string, startByte: number, continuing = false): Promise<Loaded> => {
  const read = continuing ? BigFile.GetNextWindow : BigFile.GetWindow;
  const w = normalizeBigFileTextWindow(await read(id, startByte, WINDOW_BYTES), id);
  if ((continuing && w.startByte !== startByte) || (!w.atEof && w.nextByte <= w.startByte)) {
    throw new Error("The text window is not contiguous with the previous page.");
  }
  return { rows: textRows(w), nextByte: w.nextByte, atBof: w.atBof, atEof: w.atEof, approx: w.approx };
};

const loadTextTail = async (id: string): Promise<Loaded> => {
  const w = normalizeBigFileTextWindow(await BigFile.GetTailWindow(id, WINDOW_BYTES), id);
  return { rows: textRows(w), nextByte: w.nextByte, atBof: w.atBof, atEof: w.atEof, approx: w.approx };
};

const loadTextPrev = async (id: string, currentStart: number): Promise<Loaded> => {
  const first = requireAdjacentPreviousTextWindow(
    normalizeBigFileTextWindow(
      await BigFile.GetPrevWindow(id, currentStart, PREV_LOOKBACK),
      id,
    ),
    currentStart,
  );
  return {
    rows: textRows(first).filter((r) => r.off < currentStart),
    nextByte: first.nextByte,
    atBof: first.atBof,
    atEof: false,
    approx: first.approx,
  };
};

export const loadHex = async (id: string, startByte: number): Promise<Loaded> => {
  const h = normalizeBigFileHexWindow(
    await BigFile.GetHexWindow(id, startByte, HEX_BYTES),
    id,
  );
  const out = h.lines.map((l) => ({
    gutter: Number(l.offset).toString(16).padStart(8, "0"),
    off: Number(l.offset),
    text: l.hex.padEnd(48, " ") + " |" + l.ascii + "|",
  }));
  return { rows: out, nextByte: h.nextByte, atBof: h.atBof, atEof: h.atEof, approx: false };
};

async function loadHexPrev(id: string, currentStart: number): Promise<Loaded> {
  const start = Math.floor(Math.max(0, currentStart - HEX_BYTES) / 16) * 16;
  const page = await loadHex(id, start);
  return { ...page, rows: page.rows.filter((row) => row.off < currentStart), nextByte: currentStart, atEof: false };
}

export function loadTail(id: string, total: number, view: Mode) {
  const start = Math.ceil(Math.max(0, total - HEX_BYTES) / 16) * 16;
  return view === "hex" ? loadHex(id, start) : loadTextTail(id);
}

export function useViewerPaging(
  fid: string, size: number, mode: Mode, editMode: boolean, active: boolean,
  cancelActiveSearch: () => boolean, setNote: ViewerNote, refreshLines: boolean,
) {
  const [rows, setRows] = useState<Row[]>([]);
  const [atBof, setAtBof] = useState(true);
  const [atEof, setAtEof] = useState(false);
  const [approx, setApprox] = useState(false);
  const [highlightOff, setHighlightOff] = useState<number | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const tailNextRef = useRef(0); // byte to load forward from
  const loadingRef = useRef(false);
  const loadingGenerationRef = useRef(0);
  const lastScrollTop = useRef(0);
  const wasActive = useRef(active);
  const viewRequestsRef = useRef(new LatestRequest());
  // Deferred scroll op applied after rows commit: keep position stable on
  // prepend/trim, or snap to top/bottom on reset.
  const scrollOpRef = useRef<ScrollOperation | null>(null);

  // Try twice while a local index starts. Never poll an idle page indefinitely.
  // Keep the original page, selection, match spans and scroll position.
  useEffect(() => {
    if (!active || !refreshLines || !fid || editMode || mode !== "text" || rows[0]?.gutter !== "") return;
    let current = true;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async (retry: boolean) => {
      if (loadingRef.current) return;
      try {
        const page = await loadText(fid, rows[0].off, true);
        if (!current || loadingRef.current || page.rows.length !== rows.length) return;
        if (page.rows.some((row, i) => row.off !== rows[i].off || row.text !== rows[i].text)) return;
        if (page.approx) {
          if (retry) timer = setTimeout(() => void refresh(false), 3200);
          return;
        }
        setRows(rows.map((row, i) => ({ ...row, gutter: page.rows[i].gutter, approximate: false })));
        setApprox(false);
      } catch {
        // The original page still has byte-accurate labels.
      }
    };
    timer = setTimeout(() => void refresh(true), 800);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [active, editMode, fid, mode, refreshLines, rows]);

  const viewportAnchor = useCallback(() => {
    const index = viewportRow(scrollRef.current?.scrollTop ?? lastScrollTop.current, rows.length, atBof);
    return rows[index]?.off ?? 0;
  }, [atBof, rows]);

  const applyPage = useCallback((
    page: Loaded, kind: "top" | "bottom", highlight: number | null = null, value = 0,
  ) => {
    tailNextRef.current = page.nextByte;
    setAtBof(page.atBof);
    setAtEof(page.atEof);
    setApprox(page.approx);
    setHighlightOff(highlight);
    scrollOpRef.current = { kind, value, rows: page.rows };
    setRows(page.rows);
  }, []);

  const beginPage = useCallback(() => {
    const generation = viewRequestsRef.current.begin();
    loadingGenerationRef.current = generation;
    loadingRef.current = true;
    return generation;
  }, []);

  const finishPage = useCallback((generation: number) => {
    if (loadingGenerationRef.current === generation) loadingRef.current = false;
  }, []);

  // Reset the buffer to a fresh window at startByte. scrollTo snaps the viewport.
  const reset = useCallback(
    async (id: string, startByte: number, scrollTo: "top" | "bottom" = "top", highlight: number | null = null, total = size, view = mode) => {
      const generation = beginPage();
      try {
        const end = startByte >= total && total > 0;
        const r = end ? await loadTail(id, total, view) : view === "hex"
          ? await loadHex(id, startByte - (startByte % 16)) : await loadText(id, startByte);
        if (!viewRequestsRef.current.isCurrent(generation)) return;
        applyPage(r, end ? "bottom" : scrollTo, highlight);
        return true;
      } catch (resetError) {
        if (viewRequestsRef.current.isCurrent(generation)) {
          setNote(errMessage(resetError), "error");
        }
      } finally {
        finishPage(generation);
      }
    },
    [applyPage, beginPage, finishPage, mode, setNote, size],
  );

  // Apply the deferred scroll op once rows have committed (fixed row height
  // makes prepend/trim compensation exact).
  useLayoutEffect(() => {
    const returning = !wasActive.current && active;
    wasActive.current = active;
    const el = scrollRef.current;
    if (!active || !el) return;
    if (returning) el.scrollTop = lastScrollTop.current;
    const op = scrollOpRef.current;
    if (!op || (op.rows && op.rows !== rows)) return;
    scrollOpRef.current = null;
    if (op.kind !== "delta") el.scrollLeft = 0;
    if (op.kind === "top") el.scrollTop = op.value;
    else if (op.kind === "bottom") el.scrollTop = el.scrollHeight;
    else el.scrollTop += op.value;
    // Do not interpret a jump near an edge as a request to page again.
    lastScrollTop.current = el.scrollTop;
  }, [active, rows, editMode]);

  const appendNext = useCallback(async () => {
    if (loadingRef.current || atEof || !fid) return;
    if (cancelActiveSearch()) setNote("Search stopped because the view moved.");
    const generation = beginPage();
    try {
      const r = mode === "hex" ? await loadHex(fid, tailNextRef.current) : await loadText(fid, tailNextRef.current, true);
      if (!viewRequestsRef.current.isCurrent(generation)) return;
      if (r.rows.length === 0) {
        setAtEof(true);
        return;
      }
      const merged = mergeViewerRows(rows, r.rows, r.nextByte, false);
      tailNextRef.current = merged.nextByte;
      setApprox(merged.rows.some((row) => row.approximate));
      setAtEof(r.atEof);
      if (merged.removedTop) {
        scrollOpRef.current = { kind: "delta", value: (Number(atBof) - merged.removedTop) * ROW_HEIGHT, rows: merged.rows };
        setAtBof(false);
      }
      setRows(merged.rows);
    } catch (e) {
      if (viewRequestsRef.current.isCurrent(generation)) setNote(errMessage(e), "error");
    } finally {
      finishPage(generation);
    }
  }, [atBof, atEof, beginPage, cancelActiveSearch, fid, finishPage, mode, rows, setNote]);

  const prependPrev = useCallback(async () => {
    if (loadingRef.current || atBof || !fid || rows.length === 0) return;
    if (cancelActiveSearch()) setNote("Search stopped because the view moved.");
    const generation = beginPage();
    try {
      const anchor = rows[0].off;
      const r = mode === "hex" ? await loadHexPrev(fid, anchor) : await loadTextPrev(fid, anchor);
      if (!viewRequestsRef.current.isCurrent(generation)) return;
      if (r.rows.length === 0) {
        setAtBof(true);
        return;
      }
      const merged = mergeViewerRows(rows, r.rows, tailNextRef.current, true);
      setAtBof(r.atBof);
      setApprox(merged.rows.some((row) => row.approximate));
      if (merged.removedBottom) {
        tailNextRef.current = merged.nextByte;
        setAtEof(false);
      }
      scrollOpRef.current = { kind: "delta", value: (r.rows.length - Number(r.atBof)) * ROW_HEIGHT, rows: merged.rows };
      setRows(merged.rows);
    } catch (e) {
      if (viewRequestsRef.current.isCurrent(generation)) setNote(errMessage(e), "error");
    } finally {
      finishPage(generation);
    }
  }, [atBof, beginPage, cancelActiveSearch, fid, finishPage, mode, rows, setNote]);

  const onScroll = useCallback(() => {
    const el = scrollRef.current;
    // Revealing an offscreen match can scroll a very wide row horizontally.
    // Only vertical motion should fetch pages and supersede a search.
    if (!active || !el || scrollOpRef.current || lastScrollTop.current === el.scrollTop) return;
    lastScrollTop.current = el.scrollTop;
    if (loadingRef.current) return;
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - EDGE_PX) void appendNext();
    else if (el.scrollTop <= EDGE_PX) void prependPrev();
  }, [active, appendNext, prependPrev]);

  return {
    rows, setRows, nextByte: tailNextRef.current, atBof, atEof, approx, scrollRef, scrollOpRef, highlightOff, setHighlightOff,
    beginPage, finishPage, applyPage, viewRequestsRef, viewportAnchor, reset, prependPrev, appendNext, onScroll,
  };
}
