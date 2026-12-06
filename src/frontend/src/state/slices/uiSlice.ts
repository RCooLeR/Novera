import type { StateCreator } from "zustand";
import {
  Workspace,
  Agent,
  Jobs,
  Artifacts,
  errMessage,
  type DiagnosticsResult,
  type AuditEntry,
  type Job,
  type Artifact,
} from "../../api/services";
import { activeResourceCapabilities } from "../../lib/workspace/resourceCapabilities";
import type { ViewId, StatusKind, Status, State } from "../storeTypes";
import { workspaceFileStateGeneration, jobsListRequests, artifactListRequests, auditLogRequests } from "../operations";
import { canReportWorkspaceDiagnostic, clamp } from "../reconcile";

export interface UiSlice {
  aboutOpen: boolean; // Help → About Novera dialog
  // ui
  view: ViewId;
  sidebarVisible: boolean;
  panelVisible: boolean;
  panelMounted: boolean; // stays true after first open so the terminal PTY survives toggles
  panelTab: "terminal" | "problems" | "jobs";
  jobs: Job[];
  artifacts: Artifact[];
  artifactsError: string | null;
  sidebarWidth: number;
  assistantWidth: number;
  panelHeight: number;
  paletteOpen: boolean;
  paletteMode: "files" | "commands";
  allFiles: string[];
  loadingAllFiles: boolean; // quick-open index is being (re)built
  auditOpen: boolean;
  auditEntries: AuditEntry[];
  auditLoading: boolean;
  allFilesError: string | null; // last ListAllFiles failure, for an indexing-error UI
  diagnostics: DiagnosticsResult | null;
  loadingDiagnostics: boolean;
  status: Status | null;
  openAbout: () => void;
  closeAbout: () => void;
  // actions — ui
  setView: (v: ViewId) => void;
  toggleSidebar: () => void;
  togglePanel: () => void;
  openPalette: (mode: "files" | "commands") => void;
  closePalette: () => void;
  openAuditLog: () => Promise<void>;
  closeAuditLog: () => void;
  loadAllFiles: () => Promise<void>;
  setPanelTab: (tab: "terminal" | "problems" | "jobs") => void;
  loadJobs: () => Promise<void>;
  cancelJob: (id: string) => Promise<void>;
  clearFinishedJobs: () => Promise<void>;
  loadArtifacts: () => Promise<void>;
  setArtifactArchived: (id: string, archived: boolean) => Promise<void>;
  deleteArtifact: (id: string) => Promise<void>;
  saveActiveAsArtifact: (kind: string) => Promise<void>;
  runDiagnostics: () => Promise<void>;
  showProblems: () => void;
  resizeSidebar: (delta: number) => void;
  resizeAssistant: (delta: number) => void;
  resizePanel: (delta: number) => void;
  setStatus: (message: string, kind?: StatusKind) => void;
  dismissStatus: () => void;
}

let statusTimer: ReturnType<typeof setTimeout> | undefined;

export const createUiSlice: StateCreator<State, [], [], UiSlice> = (set, get) => ({
  aboutOpen: false,
  view: "explorer",
  sidebarVisible: true,
  panelVisible: false,
  panelMounted: false,
  panelTab: "terminal",
  jobs: [],
  artifacts: [],
  artifactsError: null,
  sidebarWidth: 280,
  assistantWidth: 360,
  panelHeight: 240,
  paletteOpen: false,
  auditOpen: false,
  auditEntries: [],
  auditLoading: false,
  paletteMode: "files",
  allFiles: [],
  loadingAllFiles: false,
  allFilesError: null,
  diagnostics: null,
  loadingDiagnostics: false,
  status: null,

  openAbout: () => set({ aboutOpen: true }),
  closeAbout: () => set({ aboutOpen: false }),

  setView: (v: ViewId) => set({ view: v }),
  toggleSidebar: () => set((st) => ({ sidebarVisible: !st.sidebarVisible })),
  togglePanel: () => set((st) => ({ panelVisible: !st.panelVisible, panelMounted: st.panelMounted || !st.panelVisible })),

  openPalette: (mode) => {
    set({ paletteOpen: true, paletteMode: mode });
    if (mode === "files" && get().allFiles.length === 0) void get().loadAllFiles();
  },
  closePalette: () => set({ paletteOpen: false }),

  openAuditLog: async () => {
    const request = auditLogRequests.begin();
    set({ auditOpen: true, auditLoading: true });
    try {
      const entries = await Agent.AuditLog(500);
      if (auditLogRequests.isCurrent(request) && get().auditOpen) {
        set({ auditEntries: entries, auditLoading: false });
      }
    } catch (e) {
      if (auditLogRequests.isCurrent(request) && get().auditOpen) {
        set({ auditLoading: false });
        get().setStatus(errMessage(e), "error");
      }
    }
  },
  closeAuditLog: () => {
    auditLogRequests.invalidate();
    set({ auditOpen: false, auditLoading: false });
  },

  setPanelTab: (tab) => set({ panelTab: tab }),

  loadJobs: async () => {
    const requested = get();
    if (!requested.isOpen || requested.workspaceTransitioning) {
      jobsListRequests.invalidate();
      set({ jobs: [] });
      return;
    }
    const workspaceInstanceId = requested.workspaceInstanceId;
    const request = jobsListRequests.begin();
    try {
      const jobs = await Jobs.ListJobs();
      const current = get();
      if (
        jobsListRequests.isCurrent(request) &&
        current.workspaceInstanceId === workspaceInstanceId &&
        current.isOpen &&
        !current.workspaceTransitioning
      ) {
        set({ jobs });
      }
    } catch {
      /* ledger unavailable — leave jobs as-is */
    }
  },
  cancelJob: async (id: string) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    try {
      await Jobs.CancelJob(id);
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) await get().loadJobs();
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },
  clearFinishedJobs: async () => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    try {
      await Jobs.ClearFinished();
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) await get().loadJobs();
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },

  loadArtifacts: async () => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!get().isOpen || get().workspaceTransitioning) {
      artifactListRequests.invalidate();
      set({ artifacts: [], artifactsError: null });
      return;
    }
    const request = artifactListRequests.begin();
    try {
      const artifacts = await Artifacts.ListArtifacts();
      const st = get();
      if (
        artifactListRequests.isCurrent(request) &&
        st.workspaceInstanceId === workspaceInstanceId &&
        !st.workspaceTransitioning
      ) {
        set({ artifacts, artifactsError: null });
      }
    } catch (e) {
      const st = get();
      if (
        artifactListRequests.isCurrent(request) &&
        st.workspaceInstanceId === workspaceInstanceId &&
        !st.workspaceTransitioning
      ) {
        const message = errMessage(e);
        // Never retain actionable rows from an earlier successful load after
        // the registry has failed integrity validation.
        set({ artifacts: [], artifactsError: message });
        st.setStatus(message, "error");
      }
    }
  },
  setArtifactArchived: async (id: string, archived: boolean) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    try {
      await Artifacts.SetArchived(id, archived);
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) await get().loadArtifacts();
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },
  deleteArtifact: async (id: string) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    try {
      await Artifacts.DeleteArtifact(id);
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) await get().loadArtifacts();
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },
  // Register the active editor file as an artifact (manual, user-driven producer).
  saveActiveAsArtifact: async (kind: string) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    const resource = activeResourceCapabilities(get().tabs, get().activePath);
    const tab = resource.resource;
    if (!resource.realFile || !resource.path || !tab) {
      get().setStatus("Open a file to save it as an artifact", "error");
      return;
    }
    try {
      await Artifacts.CreateArtifact({
        id: "",
        kind,
        title: tab.name,
        path: resource.path,
        tool: "manual",
        note: "",
        sources: [],
        createdAt: 0,
        updatedAt: 0,
        archived: false,
        stale: false,
        missing: false,
      });
      if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
      await get().loadArtifacts();
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) {
        get().setStatus(`Saved ${tab.name} as a ${kind} artifact`, "success");
      }
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },
  runDiagnostics: async () => {
    const requested = get();
    if (!requested.isOpen) {
      set({ diagnostics: null });
      return;
    }
    if (requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
    set({ loadingDiagnostics: true });
    try {
      const d = await Workspace.Diagnostics();
      if (isCurrent() && workspaceFileStateGeneration === fileGeneration) set({ diagnostics: d });
    } catch (e) {
      if (isCurrent() && workspaceFileStateGeneration === fileGeneration) get().setStatus(errMessage(e), "error");
    } finally {
      if (isCurrent()) set({ loadingDiagnostics: false });
    }
  },
  showProblems: () => {
    set({ panelVisible: true, panelMounted: true, panelTab: "problems" });
    if (!get().diagnostics) void get().runDiagnostics();
  },
  resizeSidebar: (delta) => set((st) => ({ sidebarWidth: clamp(st.sidebarWidth + delta, 180, 640) })),
  resizeAssistant: (delta) => set((st) => ({ assistantWidth: clamp(st.assistantWidth - delta, 260, 720) })),
  resizePanel: (delta) => set((st) => ({ panelHeight: clamp(st.panelHeight - delta, 120, 640) })),
  loadAllFiles: async () => {
    const requested = get();
    if (!requested.isOpen) {
      set({ allFiles: [], loadingAllFiles: false, allFilesError: null });
      return;
    }
    if (requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspaceFileStateGeneration;
    const isCurrent = () => canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
    set({ loadingAllFiles: true, allFilesError: null });
    try {
      const files = await Workspace.ListAllFiles();
      if (isCurrent() && workspaceFileStateGeneration === fileGeneration) {
        set({ allFiles: files, loadingAllFiles: false });
      }
    } catch (e) {
      if (isCurrent() && workspaceFileStateGeneration === fileGeneration) {
        set({ loadingAllFiles: false, allFilesError: errMessage(e) });
        get().setStatus(errMessage(e), "error");
      }
    } finally {
      if (isCurrent() && workspaceFileStateGeneration !== fileGeneration) set({ loadingAllFiles: false });
    }
  },

  setStatus: (message: string, kind: StatusKind = "info") => {
    set({ status: { message, kind } });
    if (statusTimer) clearTimeout(statusTimer);
    // Info/success are transient; errors persist until replaced or dismissed so
    // a failure can't flash by before the user reads it.
    if (kind !== "error") {
      statusTimer = setTimeout(() => set({ status: null }), 4000);
    }
  },

  dismissStatus: () => {
    if (statusTimer) clearTimeout(statusTimer);
    set({ status: null });
  },
});
