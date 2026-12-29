import { describe, expect, it } from "vitest";
import { DEFAULT_PANEL_HEIGHT, DEFAULT_SIDEBAR_WIDTH, fitPanelLayout, type PanelLayoutOptions } from "./layoutSizing";

const defaults: PanelLayoutOptions = {
  width: 1280,
  height: 820,
  sidebarVisible: true,
  assistantVisible: true,
  preset: "conversation",
  sidebarWidth: DEFAULT_SIDEBAR_WIDTH,
  assistantWidth: null,
  panelHeight: DEFAULT_PANEL_HEIGHT,
  activePane: "conversation",
};

describe("fitPanelLayout", () => {
  it("fits both 1280px presets without charging for a separate activity bar", () => {
    expect(fitPanelLayout(defaults)).toMatchObject({
      sidebarMode: "expanded", sidebarWidth: 248, assistantWidth: 536, workspaceWidth: 496, panelHeight: 190,
    });
    expect(fitPanelLayout({ ...defaults, preset: "workspace" })).toMatchObject({
      sidebarWidth: 248, assistantWidth: 344, workspaceWidth: 688,
    });
  });

  it("keeps the navigation strip when hidden and returns unused conversation space to the workspace", () => {
    expect(fitPanelLayout({ ...defaults, sidebarVisible: false })).toMatchObject({
      sidebarMode: "hidden", sidebarWidth: 44, assistantWidth: 618, workspaceWidth: 618,
    });
    expect(fitPanelLayout({ ...defaults, assistantVisible: false })).toMatchObject({
      showWorkspace: true, showAssistant: false, assistantWidth: 0, workspaceWidth: 1032,
    });
  });

  it("fits the 900px compact rail and reserves vertical space for both workspace cards", () => {
    const compact = fitPanelLayout({ ...defaults, width: 900, height: 600, panelHeight: 990 });
    expect(compact).toMatchObject({
      sidebarMode: "compact", sidebarWidth: 56, assistantWidth: 444, workspaceWidth: 400,
      showWorkspace: true, showAssistant: true, singlePane: false,
    });
    expect(compact.panelHeight).toBe(compact.maxPanelHeight);
    expect(600 - compact.panelHeight - 3 * 8).toBeGreaterThanOrEqual(220);
  });

  it("keeps a switchable main pane when two minimum widths no longer fit", () => {
    const narrow = { ...defaults, width: 700 };
    expect(fitPanelLayout(narrow)).toMatchObject({
      singlePane: true, showAssistant: true, showWorkspace: false, assistantWidth: 644, workspaceWidth: 0,
    });
    expect(fitPanelLayout({ ...narrow, activePane: "workspace" })).toMatchObject({
      singlePane: true, showAssistant: false, showWorkspace: true, assistantWidth: 0, workspaceWidth: 644,
    });
    expect(fitPanelLayout({ ...narrow, assistantVisible: false })).toMatchObject({
      showAssistant: false, showWorkspace: true, workspaceWidth: 644,
    });
  });

  it("restores manual sizes after temporary fits, independent of the preset", () => {
    const preferences = Object.freeze({ ...defaults, sidebarWidth: 300, assistantWidth: 600, panelHeight: 460 });
    const compact = fitPanelLayout({ ...preferences, width: 900, height: 600 });
    expect(compact.assistantWidth).toBe(compact.maxAssistantWidth);
    expect(compact.panelHeight).toBeLessThan(preferences.panelHeight);
    for (const preset of ["conversation", "workspace"] as const) {
      expect(fitPanelLayout({ ...preferences, preset })).toMatchObject({
        sidebarWidth: 300, assistantWidth: 600, panelHeight: 460,
      });
    }
  });

  it("keeps fitted values within the exposed splitter limits even during transient tiny measurements", () => {
    for (const width of [0, 40, 350, 735, 736, 999, 1000, 1280, 1920]) {
      for (const size of [-100, 4000]) {
        const layout = fitPanelLayout({
          ...defaults, width, height: width / 2, sidebarWidth: size, assistantWidth: size, panelHeight: size,
        });
        expect(layout.sidebarWidth + layout.assistantWidth + layout.workspaceWidth).toBe(width);
        expect(layout.workspaceWidth).toBeGreaterThanOrEqual(0);
        for (const [value, min, max] of [
          [layout.sidebarWidth, layout.minSidebarWidth, layout.maxSidebarWidth],
          [layout.assistantWidth, layout.minAssistantWidth, layout.maxAssistantWidth],
          [layout.panelHeight, layout.minPanelHeight, layout.maxPanelHeight],
        ]) {
          expect(value).toBeGreaterThanOrEqual(min);
          expect(value).toBeLessThanOrEqual(max);
        }
        expect(layout.panelHeight).toBeLessThanOrEqual(Math.max(0, width / 2 - 24));
      }
    }
  });
});
