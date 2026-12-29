import type { StateCreator } from "zustand";
import { Artifacts, errMessage, type Artifact } from "../../api/services";
import { activeResourceCapabilities } from "../../lib/workspace/resourceCapabilities";
import { artifactListRequests } from "../operations";
import { canReportWorkspaceDiagnostic, isUnsavedResourceTab } from "../reconcile";
import type { State } from "../storeTypes";

interface ArtifactReview {
  workspaceInstanceId: number;
  tabId: number;
  path: string;
  kind: string;
}

export interface ArtifactSlice {
  artifacts: Artifact[];
  artifactsError: string | null;
  artifactReview: ArtifactReview | null;
  loadArtifacts: () => Promise<void>;
  setArtifactArchived: (id: string, archived: boolean) => Promise<void>;
  deleteArtifact: (id: string) => Promise<void>;
  saveActiveAsArtifact: (kind: string) => void;
  confirmArtifact: () => Promise<void>;
}

export const createArtifactSlice: StateCreator<State, [], [], ArtifactSlice> = (set, get) => ({
  artifacts: [],
  artifactsError: null,
  artifactReview: null,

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
  saveActiveAsArtifact: (kind) => {
    const workspaceInstanceId = get().workspaceInstanceId;
    if (!canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) return;
    const resource = activeResourceCapabilities(get().tabs, get().activePath);
    const tab = resource.resource;
    if (!resource.realFile || !resource.path || !tab) {
      get().setStatus("Open a file to save it as an artifact", "error");
      return;
    }
    if (isUnsavedResourceTab(tab) || tab.staleOnDisk) {
      get().setStatus("Save or reload this file before registering an artifact.", "error");
      return;
    }
    set({ artifactReview: { workspaceInstanceId, tabId: tab.instanceId, path: resource.path, kind } });
  },

  confirmArtifact: async () => {
    const state = get();
    const review = state.artifactReview;
    if (!review) return;
    set({ artifactReview: null });
    const { workspaceInstanceId, path, kind } = review;
    if (!canReportWorkspaceDiagnostic(state, workspaceInstanceId)) return;
    const tab = state.tabs.find((item) => item.instanceId === review.tabId && item.path === path);
    if (!tab || state.activePath !== path || isUnsavedResourceTab(tab) || tab.staleOnDisk) {
      state.setStatus("The file changed. Review it again before registering.", "error");
      return;
    }
    try {
      await Artifacts.CreateArtifact({
        id: "",
        kind,
        title: tab.name,
        path,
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
        get().setStatus(`Registered ${tab.name} as an artifact`, "success");
      }
    } catch (e) {
      if (canReportWorkspaceDiagnostic(get(), workspaceInstanceId)) get().setStatus(errMessage(e), "error");
    }
  },
});
