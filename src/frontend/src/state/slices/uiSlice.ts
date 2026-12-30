import type { StateCreator } from "zustand";
import {
  Workspace,
  Agent,
  Jobs,
  errMessage,
  type DiagnosticsResult,
  type AuditEntry,
  type Job,
} from "../../api/services";
import type { StatusKind, Status, State } from "../storeTypes";
import {
  workspacePathStateGeneration,
  jobsListRequests,
  auditLogRequests,
  diagnosticsRequests,
  fileIndexRequests,
} from "../operations";
import { canReportWorkspaceDiagnostic } from "../reconcile";

export interface UiSlice {
  aboutOpen: boolean; // Help → About Novera dialog
  quitReviewOpen: boolean;
  settingsOpen: boolean;
  // ui
  panelVisible: boolean;
  panelMounted: boolean; // stays true after first open so the terminal PTY survives toggles
  panelTab: "terminal" | "problems" | "jobs";
  jobs: Job[];
  paletteOpen: boolean;
  paletteMode: "files" | "commands";
  allFiles: string[];
  loadingAllFiles: boolean; // quick-open index is being (re)built
  auditOpen: boolean;
  auditEntries: AuditEntry[];
  auditLoading: boolean;
  auditError: string;
  allFilesError: string | null; // last ListAllFiles failure, for an indexing-error UI
  diagnostics: DiagnosticsResult | null;
  diagnosticsError: string | null;
  loadingDiagnostics: boolean;
  status: Status | null;
  openAbout: () => void;
  closeAbout: () => void;
  openQuitReview: () => void;
  closeQuitReview: () => void;
  openSettings: () => void;
  closeSettings: () => void;
  // actions — ui
  togglePanel: () => void;
  openPalette: (mode: "files" | "commands") => void;
  closePalette: () => void;
  openAuditLog: () => Promise<void>;
  closeAuditLog: () => void;
  clearAuditLog: () => Promise<void>;
  loadAllFiles: () => Promise<void>;
  setPanelTab: (tab: "terminal" | "problems" | "jobs") => void;
  loadJobs: () => Promise<void>;
  cancelJob: (id: string) => Promise<void>;
  clearFinishedJobs: () => Promise<void>;
  cancelDiagnostics: () => void;
  runDiagnostics: () => Promise<void>;
  showProblems: () => void;
  setStatus: (message: string, kind?: StatusKind) => void;
  dismissStatus: () => void;
}

let statusTimer: ReturnType<typeof setTimeout> | undefined;

export const createUiSlice: StateCreator<State, [], [], UiSlice> = (set, get) => ({
  aboutOpen: false,
  quitReviewOpen: false,
  settingsOpen: false,
  panelVisible: false,
  panelMounted: false,
  panelTab: "terminal",
  jobs: [],
  paletteOpen: false,
  auditOpen: false,
  auditEntries: [],
  auditLoading: false,
  auditError: "",
  paletteMode: "files",
  allFiles: [],
  loadingAllFiles: false,
  allFilesError: null,
  diagnostics: null,
  diagnosticsError: null,
  loadingDiagnostics: false,
  status: null,

  openAbout: () => set({ aboutOpen: true }),
  closeAbout: () => set({ aboutOpen: false }),
  openQuitReview: () => set({ quitReviewOpen: true }),
  closeQuitReview: () => set({ quitReviewOpen: false }),
  openSettings: () => set({ settingsOpen: true }),
  closeSettings: () => set({ settingsOpen: false }),

  togglePanel: () => set((st) => ({
    panelVisible: !st.panelVisible, panelMounted: true, activePane: "workspace", sidebarDrawerOpen: false,
  })),

  openPalette: (mode) => {
    if (mode === "commands") fileIndexRequests.invalidate();
    set({ paletteOpen: true, paletteMode: mode, loadingAllFiles: false });
    if (mode === "files") void get().loadAllFiles();
  },
  closePalette: () => {
    fileIndexRequests.invalidate();
    set({ paletteOpen: false, loadingAllFiles: false });
  },

  openAuditLog: async () => {
    const request = auditLogRequests.begin();
    set({ auditOpen: true, auditLoading: true, auditError: "" });
    try {
      const entries = await Agent.AuditLog(500);
      if (auditLogRequests.isCurrent(request) && get().auditOpen) {
        set({ auditEntries: entries, auditLoading: false });
      }
    } catch (e) {
      if (auditLogRequests.isCurrent(request) && get().auditOpen) {
        set({ auditLoading: false, auditEntries: [], auditError: errMessage(e) });
      }
    }
  },
  clearAuditLog: async () => {
    if (get().auditLoading || get().chatStreaming || !get().auditOpen) return;
    const request = auditLogRequests.begin();
    set({ auditLoading: true });
    try {
      await Agent.ClearAuditLog();
      if (auditLogRequests.isCurrent(request)) set({ auditEntries: [] });
    } catch (error) {
      get().setStatus(errMessage(error), "error");
    } finally {
      if (auditLogRequests.isCurrent(request)) set({ auditLoading: false });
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

  cancelDiagnostics: () => {
    diagnosticsRequests.invalidate();
    set({ diagnostics: null, diagnosticsError: "Scan stopped.", loadingDiagnostics: false });
  },
  runDiagnostics: async () => {
    const requested = get();
    if (!requested.isOpen) {
      set({ diagnostics: null, diagnosticsError: null });
      return;
    }
    if (requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspacePathStateGeneration;
    const request = diagnosticsRequests.begin();
    const isCurrent = () => diagnosticsRequests.isCurrent(request) && canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
    set({ loadingDiagnostics: true, diagnosticsError: null });
    try {
      const d = await diagnosticsRequests.track(request, Workspace.Diagnostics());
      if (isCurrent() && workspacePathStateGeneration === fileGeneration) set({ diagnostics: d });
    } catch (e) {
      if (isCurrent() && workspacePathStateGeneration === fileGeneration) set({ diagnostics: null, diagnosticsError: errMessage(e) });
    } finally {
      if (isCurrent()) {
        set({ loadingDiagnostics: false });
        if (workspacePathStateGeneration !== fileGeneration) {
          set({ diagnostics: null, diagnosticsError: "Workspace files changed during the scan. Run the scan again." });
        }
      }
    }
  },
  showProblems: () => {
    set({ panelVisible: true, panelMounted: true, panelTab: "problems", activePane: "workspace", sidebarDrawerOpen: false });
  },
  loadAllFiles: async () => {
    const requested = get();
    if (!requested.isOpen) {
      set({ allFiles: [], loadingAllFiles: false, allFilesError: null });
      return;
    }
    if (requested.workspaceTransitioning) return;
    const workspaceInstanceId = requested.workspaceInstanceId;
    const fileGeneration = workspacePathStateGeneration;
    const request = fileIndexRequests.begin();
    const isCurrent = () => fileIndexRequests.isCurrent(request) && canReportWorkspaceDiagnostic(get(), workspaceInstanceId);
    set({ loadingAllFiles: true, allFilesError: null });
    try {
      const files = await fileIndexRequests.track(request, Workspace.ListAllFiles());
      if (isCurrent() && workspacePathStateGeneration === fileGeneration) {
        set({ allFiles: files, loadingAllFiles: false });
      }
    } catch (e) {
      if (isCurrent() && workspacePathStateGeneration === fileGeneration) {
        set({ loadingAllFiles: false, allFilesError: errMessage(e) });
        get().setStatus(errMessage(e), "error");
      }
    } finally {
      if (isCurrent() && workspacePathStateGeneration !== fileGeneration) {
        set({ loadingAllFiles: false, allFilesError: "Workspace files changed during indexing." });
      }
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
