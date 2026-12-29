export const DEFAULT_SIDEBAR_WIDTH = 248;
export const DEFAULT_PANEL_HEIGHT = 190;

const COMPACT_BREAKPOINT = 1000;
const MIN_CONVERSATION_WIDTH = 320;
const MIN_WORKSPACE_WIDTH = 360;
const MIN_EDITOR_HEIGHT = 220;
const GAP = 8;

export type LayoutPreset = "conversation" | "workspace";
export type ActivePane = "conversation" | "workspace";

export interface PanelLayoutOptions {
  width: number;
  height: number;
  sidebarVisible: boolean;
  assistantVisible: boolean;
  preset: LayoutPreset;
  sidebarWidth: number;
  /** Null follows the preset. A manual preference survives temporary fits. */
  assistantWidth: number | null;
  panelHeight: number;
  activePane: ActivePane;
}

export interface PanelLayout {
  sidebarMode: "expanded" | "hidden" | "compact";
  sidebarWidth: number;
  assistantWidth: number;
  workspaceWidth: number;
  showAssistant: boolean;
  showWorkspace: boolean;
  singlePane: boolean;
  panelHeight: number;
  minPanelHeight: number;
  maxPanelHeight: number;
  minSidebarWidth: number;
  maxSidebarWidth: number;
  minAssistantWidth: number;
  maxAssistantWidth: number;
}

export const clamp = (value: number, min: number, max: number) => Math.min(Math.max(value, min), max);

/** Fit the measured client area without writing fitted dimensions back to preferences. */
export function fitPanelLayout(options: PanelLayoutOptions): PanelLayout {
  const width = Math.max(0, options.width);
  const compact = width < COMPACT_BREAKPOINT;
  const sidebarMode = !options.sidebarVisible ? "hidden" : compact ? "compact" : "expanded";
  const expanded = sidebarMode === "expanded";
  const rail = Math.min(width, sidebarMode === "hidden" ? 44 : 56);
  const reserved = MIN_WORKSPACE_WIDTH + (options.assistantVisible ? MIN_CONVERSATION_WIDTH : 0);
  const minSidebarWidth = expanded ? 208 : rail;
  const maxSidebarWidth = expanded ? Math.min(480, width - reserved) : rail;
  const sidebarWidth = clamp(options.sidebarWidth, minSidebarWidth, maxSidebarWidth);

  // Column widths include their own gutters. No extra activity bar or
  // splitter track is subtracted from the measured width.
  const available = width - sidebarWidth;
  const singlePane = options.assistantVisible && available < reserved;
  const showAssistant = options.assistantVisible && (!singlePane || options.activePane === "conversation");
  const showWorkspace = !singlePane || options.activePane === "workspace";
  const split = showAssistant && showWorkspace;
  const soleWidth = showAssistant ? available : 0;
  const minAssistantWidth = split ? MIN_CONVERSATION_WIDTH : soleWidth;
  const maxAssistantWidth = split ? available - MIN_WORKSPACE_WIDTH : soleWidth;
  const presetWidth =
    options.preset === "workspace"
      ? 344
      : sidebarMode === "hidden"
        ? available / 2
        : Math.max(available / 2, available - (compact ? 400 : 496));
  const assistantWidth = clamp(options.assistantWidth ?? Math.round(presetWidth), minAssistantWidth, maxAssistantWidth);

  // The workspace has top and bottom padding plus a gap above the panel.
  // On very short windows both cards share the limited vertical space.
  const vertical = Math.max(0, options.height - 3 * GAP);
  const minPanelHeight = Math.min(120, Math.floor(vertical * 0.4));
  const maxPanelHeight = clamp(vertical - MIN_EDITOR_HEIGHT, minPanelHeight, 640);
  return {
    sidebarMode,
    sidebarWidth,
    assistantWidth,
    workspaceWidth: available - assistantWidth,
    showAssistant,
    showWorkspace,
    singlePane,
    panelHeight: clamp(options.panelHeight, minPanelHeight, maxPanelHeight),
    minPanelHeight,
    maxPanelHeight,
    minSidebarWidth,
    maxSidebarWidth,
    minAssistantWidth,
    maxAssistantWidth,
  };
}
