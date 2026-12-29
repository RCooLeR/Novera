import { useLayoutEffect, useRef, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from "react";
import { clamp } from "../../lib/ui/layoutSizing";

interface SplitterProps {
  axis: "x" | "y";
  side: "left" | "right" | "top";
  /** Physical pointer movement. Left and top edges grow with negative deltas. */
  onResize: (delta: number) => void;
  value: number;
  min: number;
  max: number;
  label?: string;
  controls?: string;
}

export default function Splitter({ axis, side, onResize, value, min, max, label, controls }: SplitterProps) {
  const size = clamp(value, min, max);
  const direction = side === "right" ? 1 : -1;
  const endDrag = useRef<(() => void) | null>(null);
  const current = useRef({ size, min, max, onResize });
  // A drag can span several renders or several moves before React commits.
  // Keep the fitted bounds and callback current without restarting capture.
  useLayoutEffect(() => {
    current.current = { size, min, max, onResize };
  });
  useLayoutEffect(() => () => endDrag.current?.(), [axis, side]);

  function resizeTo(requested: number) {
    const state = current.current;
    const next = clamp(requested, state.min, state.max);
    const delta = (next - state.size) * direction;
    state.size = next;
    if (delta !== 0) state.onResize(delta);
  }

  function onPointerDown(event: ReactPointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || endDrag.current || min === max) return;
    event.preventDefault();
    const target = event.currentTarget;
    const { pointerId } = event;
    target.focus({ preventScroll: true });
    const initial = current.current.size;
    const origin = axis === "x" ? event.clientX : event.clientY;
    const { cursor, userSelect } = document.body.style;

    const move = (ev: PointerEvent) => {
      if (ev.pointerId !== pointerId) return;
      const coordinate = axis === "x" ? ev.clientX : ev.clientY;
      resizeTo(initial + (coordinate - origin) * direction);
    };
    const release = (ev: PointerEvent) => {
      if (ev.pointerId === pointerId) finish();
    };
    const finish = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", release);
      window.removeEventListener("pointercancel", release);
      window.removeEventListener("blur", finish);
      target.removeEventListener("lostpointercapture", release);
      if (target.hasPointerCapture?.(pointerId)) target.releasePointerCapture(pointerId);
      document.body.style.cursor = cursor;
      document.body.style.userSelect = userSelect;
      endDrag.current = null;
    };

    try {
      target.setPointerCapture?.(pointerId);
    } catch {
      // Window listeners still track the pointer when capture is unavailable.
    }
    endDrag.current = finish;
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", release);
    window.addEventListener("pointercancel", release);
    window.addEventListener("blur", finish);
    target.addEventListener("lostpointercapture", release);
    document.body.style.cursor = axis === "x" ? "col-resize" : "row-resize";
    document.body.style.userSelect = "none";
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    const backward = axis === "x" ? "ArrowLeft" : "ArrowUp";
    const forward = axis === "x" ? "ArrowRight" : "ArrowDown";
    const key = event.key;
    if (key !== "Home" && key !== "End" && key !== backward && key !== forward) return;
    event.preventDefault();
    event.stopPropagation();
    if (key === "Home" || key === "End") {
      resizeTo(key === "Home" ? min : max);
    } else {
      resizeTo(current.current.size + (key === backward ? -10 : 10) * direction);
    }
  }

  return (
    <div
      className={`splitter splitter--${side}`}
      role="separator"
      tabIndex={min === max ? -1 : 0}
      aria-disabled={min === max || undefined}
      aria-label={label ?? `Resize ${axis === "x" ? "panel width" : "panel height"}`}
      aria-controls={controls}
      aria-orientation={axis === "x" ? "vertical" : "horizontal"}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={size}
      aria-valuetext={`${Math.round(size)} pixels`}
      onPointerDown={onPointerDown}
      onKeyDown={onKeyDown}
    />
  );
}
