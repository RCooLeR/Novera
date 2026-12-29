import type { StateCreator } from "zustand";
import {
  clamp,
  DEFAULT_PANEL_HEIGHT,
  DEFAULT_SIDEBAR_WIDTH,
  fitPanelLayout,
  type ActivePane,
  type LayoutPreset,
} from "../../lib/ui/layoutSizing";
import type { State, ViewId } from "../storeTypes";

export interface LayoutSlice {
  viewportWidth: number;
  viewportHeight: number;
  layoutPreset: LayoutPreset;
  activePane: ActivePane;
  view: ViewId;
  sidebarVisible: boolean;
  sidebarDrawerOpen: boolean;
  assistantVisible: boolean;
  sidebarWidth: number;
  assistantWidth: number | null;
  panelHeight: number;
  setViewport: (width: number, height: number) => void;
  setLayoutPreset: (preset: LayoutPreset) => void;
  resetLayout: () => void;
  setView: (view: ViewId) => void;
  toggleSidebar: () => void;
  closeSidebarDrawer: () => void;
  toggleAssistant: () => void;
  showConversation: () => void;
  showWorkspace: () => void;
  showWorkspaceOnly: () => void;
  resizeSidebar: (delta: number) => void;
  resizeAssistant: (delta: number) => void;
  resizePanel: (delta: number) => void;
}

const defaults = {
  layoutPreset: "conversation",
  activePane: "conversation",
  sidebarVisible: true,
  sidebarDrawerOpen: false,
  assistantVisible: true,
  sidebarWidth: DEFAULT_SIDEBAR_WIDTH,
  assistantWidth: null,
  panelHeight: DEFAULT_PANEL_HEIGHT,
} as const;

// Store preferred sizes only. An automatic fit never becomes a manual resize.
export function selectPanelLayout(state: LayoutSlice) {
  return fitPanelLayout({
    width: state.viewportWidth,
    height: state.viewportHeight,
    sidebarVisible: state.sidebarVisible,
    assistantVisible: state.assistantVisible,
    preset: state.layoutPreset,
    sidebarWidth: state.sidebarWidth,
    assistantWidth: state.assistantWidth,
    panelHeight: state.panelHeight,
    activePane: state.activePane,
  });
}

export const createLayoutSlice: StateCreator<State, [], [], LayoutSlice> = (set, get) => ({
  ...defaults,
  view: "tasks",
  viewportWidth: 1280,
  viewportHeight: 820,

  setViewport: (viewportWidth, viewportHeight) => {
    const state = get();
    const size = { viewportWidth, viewportHeight };
    const keepDrawer = state.sidebarDrawerOpen && selectPanelLayout({ ...state, ...size }).sidebarMode === "compact";
    set({ ...size, sidebarDrawerOpen: keepDrawer });
  },
  setLayoutPreset: (layoutPreset) => set({
    layoutPreset, assistantWidth: null, assistantVisible: true, activePane: layoutPreset, sidebarDrawerOpen: false,
  }),
  resetLayout: () => set(defaults),
  setView: (view) => set((state) => ({
    view,
    sidebarVisible: true,
    sidebarDrawerOpen: selectPanelLayout({ ...state, sidebarVisible: true }).sidebarMode === "compact",
  })),
  toggleSidebar: () => set((state) => ({ sidebarVisible: !state.sidebarVisible, sidebarDrawerOpen: false })),
  closeSidebarDrawer: () => set({ sidebarDrawerOpen: false }),
  toggleAssistant: () => {
    const layout = selectPanelLayout(get());
    if (!layout.showAssistant) get().showConversation();
    else if (layout.singlePane) get().showWorkspace();
    else get().showWorkspaceOnly();
  },
  showConversation: () => set({ assistantVisible: true, activePane: "conversation", sidebarDrawerOpen: false }),
  showWorkspace: () => set({ activePane: "workspace", sidebarDrawerOpen: false }),
  showWorkspaceOnly: () => set({ assistantVisible: false, activePane: "workspace", sidebarDrawerOpen: false }),
  resizeSidebar: (delta) => {
    const layout = selectPanelLayout(get());
    if (layout.sidebarMode !== "expanded") return;
    const sidebarWidth = clamp(layout.sidebarWidth + delta, layout.minSidebarWidth, layout.maxSidebarWidth);
    if (sidebarWidth !== layout.sidebarWidth) set({ sidebarWidth });
  },
  resizeAssistant: (delta) => {
    const layout = selectPanelLayout(get());
    if (!layout.showAssistant || !layout.showWorkspace) return;
    const assistantWidth = clamp(layout.assistantWidth + delta, layout.minAssistantWidth, layout.maxAssistantWidth);
    if (assistantWidth !== layout.assistantWidth) set({ assistantWidth });
  },
  resizePanel: (delta) => {
    const layout = selectPanelLayout(get());
    if (!layout.showWorkspace) return;
    const panelHeight = clamp(layout.panelHeight - delta, layout.minPanelHeight, layout.maxPanelHeight);
    if (panelHeight !== layout.panelHeight) set({ panelHeight });
  },
});
