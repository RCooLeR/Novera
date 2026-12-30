// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AboutModal from "./AboutModal";

const mocks = vi.hoisted(() => ({ load: vi.fn(), close: vi.fn(), build: vi.fn(), open: true }));
vi.mock("../../state/store", () => ({ useStore: (select: (state: unknown) => unknown) => select({ aboutOpen: mocks.open, closeAbout: mocks.close }) }));
vi.mock("../../api/services", () => ({ Shell: { BuildInfo: mocks.build }, errMessage: String }));
vi.mock("./loadThirdPartyNotices", () => ({ loadThirdPartyNotices: mocks.load }));
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  mocks.open = true;
  mocks.load.mockReset();
  mocks.close.mockReset();
  mocks.build.mockReset().mockResolvedValue({ productName: "Novera", version: "test", commit: "test", channel: "test", goVersion: "test", wailsVersion: "test" });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });
async function render() { await act(async () => root.render(createElement(AboutModal))); }
it("ends the loading indicator when build identity fails", async () => {
  mocks.build.mockRejectedValue(new Error("fixture failure"));
  await render();
  expect(host.textContent).toContain("Build identity unavailable");
  expect(host.textContent).not.toContain("Loading build identity");
});
async function click(label: string) {
  const button = [...host.querySelectorAll("button")].find((item) => item.textContent === label);
  expect(button).toBeTruthy();
  await act(async () => button!.click());
}
it("loads offline notices only on request and displays original text accessibly", async () => {
  mocks.load.mockResolvedValue("<b>Original license text</b>");
  await render();
  expect(mocks.load).not.toHaveBeenCalled();
  await vi.waitFor(() => expect(document.activeElement?.textContent).toBe("Close"));
  await click("Third-party notices");
  expect(mocks.load).toHaveBeenCalledOnce();
  expect(document.activeElement?.textContent).toBe("Third-party notices");
  const text = host.querySelector("pre")!;
  expect(text.textContent).toBe("<b>Original license text</b>");
  expect(text.querySelector("b")).toBeNull();
  expect(text.tabIndex).toBe(0);
  await click("Back to About");
  expect(host.querySelector('[aria-label="About Novera"]')).toBeTruthy();
  expect(document.activeElement?.textContent).toBe("Third-party notices");
  await click("Close");
  expect(mocks.close).toHaveBeenCalledOnce();
});
it("aborts an obsolete load and allows retry after an opaque error", async () => {
  let signal: AbortSignal | undefined;
  mocks.load.mockImplementation((value: AbortSignal) => { signal = value; return new Promise(() => {}); });
  await render(); await click("Third-party notices");
  expect(host.querySelector('[role="status"]')?.textContent).toContain("Loading");
  await click("Back to About");
  expect(signal?.aborted).toBe(true);
  mocks.load.mockRejectedValue(new Error("private path"));
  await click("Third-party notices");
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("Could not load bundled notices");
  expect(host.textContent).not.toContain("private path");
});

import { buildIdentityText } from "./aboutBuildIdentity";

describe("buildIdentityText", () => {
  it("renders the executable identity without inventing missing values", () => {
    expect(
      buildIdentityText({
        productName: "Novera",
        version: "1.2.3",
        commit: "abc123",
        buildDate: "2026-07-17T10:00:00Z",
        channel: "stable",
        dirty: false,
        goVersion: "go1.27.0",
        wailsVersion: "v3.0.0-beta.15",
      }),
    ).toBe("Novera 1.2.3 · stable · commit abc123 · built 2026-07-17T10:00:00Z");
  });

  it("marks locally modified builds", () => {
    expect(
      buildIdentityText({
        productName: "Novera",
        version: "0.1.0-dev",
        commit: "unknown",
        buildDate: "unknown",
        channel: "development",
        dirty: true,
        goVersion: "go1.27.0",
        wailsVersion: "v3.0.0-beta.15",
      }),
    ).toBe("Novera 0.1.0-dev · development · commit unknown, locally modified");
  });
});
