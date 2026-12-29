// @vitest-environment jsdom
import { act, createElement, type ComponentProps } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import Splitter from "./Splitter";

let host: HTMLDivElement;
let root: Root;
const onResize = vi.fn();

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  onResize.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.style.cursor = "";
  document.body.style.userSelect = "";
  vi.unstubAllGlobals();
});

async function render(props: Partial<ComponentProps<typeof Splitter>> = {}) {
  await act(async () => root.render(createElement(Splitter, {
    axis: "x", side: "right", label: "Resize conversation", controls: "conversation",
    min: 320, max: 500, value: 400, onResize, ...props,
  })));
  return host.querySelector<HTMLDivElement>('[role="separator"]')!;
}

function press(handle: HTMLElement, key: string) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
  handle.dispatchEvent(event);
  return event.defaultPrevented;
}

function pointer(target: EventTarget, type: string, x: number, pointerId = 1) {
  target.dispatchEvent(new window.PointerEvent(type, { pointerId, clientX: x, bubbles: true, cancelable: true }));
}

describe("Splitter", () => {
  it("provides a named focus target and the fitted range in CSS pixels", async () => {
    const handle = await render({ value: 600 });
    expect(handle.tabIndex).toBe(0);
    expect(handle.getAttribute("aria-label")).toBe("Resize conversation");
    expect(handle.getAttribute("aria-controls")).toBe("conversation");
    expect(handle.getAttribute("aria-orientation")).toBe("vertical");
    expect(handle.getAttribute("aria-valuemin")).toBe("320");
    expect(handle.getAttribute("aria-valuemax")).toBe("500");
    expect(handle.getAttribute("aria-valuenow")).toBe("500");
    expect(handle.getAttribute("aria-valuetext")).toBe("500 pixels");
  });

  it("uses physical arrow deltas and stops at the keyboard limits", async () => {
    const handle = await render({ value: 496 });
    expect(press(handle, "ArrowDown")).toBe(false);
    expect(press(handle, "ArrowRight")).toBe(true);
    press(handle, "ArrowRight");
    press(handle, "Home");
    press(handle, "ArrowLeft");
    press(handle, "End");
    expect(onResize.mock.calls).toEqual([[4], [-180], [180]]);
  });

  it("inverts Home and End for the top edge while keeping physical arrow motion", async () => {
    const handle = await render({ axis: "y", side: "top", label: "Resize terminal", min: 120, max: 300, value: 190 });
    expect(handle.getAttribute("aria-orientation")).toBe("horizontal");
    expect(press(handle, "ArrowRight")).toBe(false);
    press(handle, "ArrowUp");
    press(handle, "Home");
    press(handle, "End");
    expect(onResize.mock.calls).toEqual([[-10], [80], [-180]]);
  });

  it("tracks one pointer, clamps its travel and uses updated bounds during the drag", async () => {
    const handle = await render({ side: "left" });
    pointer(handle, "pointerdown", 200);
    expect(document.activeElement).toBe(handle);
    pointer(window, "pointermove", 250, 2);
    pointer(window, "pointerup", 250, 2);
    pointer(window, "pointermove", 0);
    pointer(window, "pointermove", 50);
    expect(onResize.mock.calls).toEqual([[-100]]);
    const updated = vi.fn();
    await render({ side: "left", value: 500, min: 380, onResize: updated });
    pointer(window, "pointermove", 350);
    pointer(window, "pointercancel", 350);
    pointer(window, "pointermove", 120);
    expect(updated.mock.calls).toEqual([[120]]);
    expect(document.body.style.cursor).toBe("");
  });

  it("restores previous styles and removes drag listeners on blur and unmount", async () => {
    document.body.style.cursor = "crosshair";
    document.body.style.userSelect = "text";
    const handle = await render();
    pointer(handle, "pointerdown", 200);
    window.dispatchEvent(new Event("blur"));
    expect(document.body.style.cursor).toBe("crosshair");
    pointer(handle, "pointerdown", 200);
    expect(document.body.style.userSelect).toBe("none");
    await act(async () => root.render(null));
    pointer(window, "pointermove", 210);
    expect(onResize).not.toHaveBeenCalled();
    expect(document.body.style.userSelect).toBe("text");
    expect(document.body.style.cursor).toBe("crosshair");
  });
});
