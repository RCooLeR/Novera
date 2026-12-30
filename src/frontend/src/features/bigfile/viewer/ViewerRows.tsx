import { Fragment, memo, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import type { LineTokenizer } from "./lineHighlight";
import { canFillViewport, ROW_HEIGHT, visibleRange } from "./viewportRows";
import type { ViewerRow } from "./viewportRows";
import "./viewer.css";

const Row = memo(function Row({ row, hit, continuation, tokenize }: {
  row: ViewerRow;
  hit: boolean;
  continuation: boolean;
  tokenize: LineTokenizer | null;
}) {
  // A wide row must remain selectable without generating thousands of spans.
  const segs = tokenize && row.text.length <= 2048 ? tokenize(row.text) : null;
  const invalid = row.text.includes("\uFFFD");
  return (
    <div className={`bfv__row${hit ? " hit" : ""}`}>
      <span className="bfv__gutter" title={`Byte ${row.off.toLocaleString()}`}>
        {invalid && <span className="bfv__warning" title="Replacement character in text. Check the source bytes in hex view.">⚠ </span>}
        {continuation && <span title="Continuation of the previous line">↳ </span>}
        {row.gutter ? <>{row.approximate && "≈"}{row.gutter}</> : `@${row.off}`}
      </span>
      <span className="bfv__text">
        {hit && row.matchFrom !== undefined && row.matchTo !== undefined ? (
          <>
            {row.text.slice(0, row.matchFrom)}
            <span className="bfv__match">{row.text.slice(row.matchFrom, row.matchTo) || "\u200b"}</span>
            {row.text.slice(row.matchTo)}
          </>
        ) : segs ? (
          segs.map((s, j) => s.c ? <span key={j} className={s.c}>{s.t}</span> : <Fragment key={j}>{s.t}</Fragment>)
        ) : row.text || " "}
      </span>
    </div>
  );
});

interface ViewerRowsProps {
  name: string;
  rows: ViewerRow[];
  nextByte: number;
  atBof: boolean;
  atEof: boolean;
  highlightOff: number | null;
  scrollRef: RefObject<HTMLDivElement | null>;
  tokenize: LineTokenizer | null;
  onScroll: () => void;
  earlier: () => void;
  later: () => void;
}

export default function ViewerRows({
  name, rows, nextByte, atBof, atEof, highlightOff, scrollRef, tokenize, onScroll, earlier, later,
}: ViewerRowsProps) {
  const [viewport, setViewport] = useState({ top: 0, height: 600 });
  const revealed = useRef<ViewerRow | null>(null);
  const { first, end } = visibleRange(viewport.top, viewport.height, rows.length, atBof);
  const offset = (row: number) => row * ROW_HEIGHT;

  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const measure = () => {
      const top = el.scrollTop;
      const height = el.clientHeight;
      setViewport((prev) => prev.top === top && prev.height === height ? prev : { top, height });
    };
    const fill = () => {
      measure();
      if (canFillViewport(rows) && el.clientHeight > 0 && el.scrollHeight <= el.clientHeight) {
        if (!atEof) later();
        else if (!atBof) earlier();
      }
    };
    // The parent adjusts the scroll position after prepending or jumping.
    // Measure after those layout effects, including when no scrollbar exists.
    const frame = requestAnimationFrame(fill);
    const observer = new ResizeObserver(fill);
    observer.observe(el);
    el.addEventListener("scroll", measure);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      el.removeEventListener("scroll", measure);
    };
  }, [scrollRef, rows, atBof, atEof, earlier, later]);

  useEffect(() => {
    if (highlightOff === null) {
      revealed.current = null;
      return;
    }
    const el = scrollRef.current;
    const mark = el?.querySelector<HTMLElement>(".bfv__match");
    if (!el || !mark) return;
    const row = rows.find((r) => r.matchFrom !== undefined);
    if (!row || row === revealed.current) return;
    revealed.current = row;
    const gutter = mark.closest(".bfv__row")?.querySelector(".bfv__gutter")?.clientWidth ?? 0;
    const left = mark.getBoundingClientRect().left - el.getBoundingClientRect().left;
    el.scrollLeft += left - gutter - 24;
  }, [scrollRef, rows, first, end, highlightOff]);

  return (
    <div className="bfv__body" ref={scrollRef} onScroll={onScroll} role="region"
      tabIndex={0} aria-label={`${name} large-file contents`}
      onWheel={(e) => {
        const el = e.currentTarget;
        if (e.deltaY < 0 && el.scrollTop <= 0 && !atBof) earlier();
        if (e.deltaY > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight && !atEof) later();
      }}>
      {!atBof && <button type="button" className="bfv__edge" onClick={earlier}>↑ Load earlier rows</button>}
      <div className="bfv__page" style={{ height: offset(rows.length), paddingTop: offset(first) }}>
        {rows.slice(first, end).map((row, i) => {
          const index = first + i;
          const next = rows[index + 1]?.off ?? nextByte;
          return (
            <Row key={row.off} row={row} tokenize={tokenize}
              hit={highlightOff !== null && row.off <= highlightOff && highlightOff < next}
              continuation={!!row.continuation} />
          );
        })}
      </div>
      {!atEof && rows.length > 0 && <button type="button" className="bfv__edge" onClick={later}>↓ Load later rows</button>}
      {atEof && rows.length > 0 && <div className="bfv__edge">End of file</div>}
      {rows.length === 0 && <div className="bfv__edge" role="status">{atEof ? (atBof ? "Empty file" : "End of file") : "Loading…"}</div>}
    </div>
  );
}
