import { useEffect, useLayoutEffect } from "react";
import { Events, Window } from "@wailsio/runtime";
import { useStore } from "./state/store";
import { keyboardShortcutKey } from "./app/keyboardShortcuts";
import BootSplash from "./app/BootSplash";
import { useResolvedTheme } from "./hooks/useResolvedTheme";
import { useWorkspaceTrust } from "./app/workspaceTrust";
import { SettingsModal } from "./features/settings";
import { reviewUnsavedChanges, runMenuAction } from "./app/menuActions";
import QuitReviewModal from "./app/QuitReviewModal";
import FolderReview from "./app/FolderReview";
import { blockNativeClose, needsCloseReview } from "./state/sessionReview";
import RecoveryBoundary from "./components/RecoveryBoundary";
import {
  parseAgentEvent,
  parseBigFileJobEnd,
  parseBigFileJobProgress,
  parseBigFileJobStart,
  parseChangedFile,
  parseErrorMessage,
  parseLLMEvent,
  parseMenuAction,
} from "./app/bridgeEvents";
import Workbench from "./app/Workbench";
import { ClearChatModal } from "./features/assistant";
import { CloseTabModal, SaveCopyModal } from "./features/editor";
import DraftRecoveryModal from "./features/editor/DraftRecoveryModal";
import RetainedEdits from "./features/bigfile/viewer/RetainedEdits";
import StatusBar from "./app/StatusBar";
import Welcome from "./app/Welcome";
import { ConfirmDeleteModal, FileContextMenu, FileOpModal } from "./features/explorer";
import { CommandPalette } from "./features/palette";
import { CleanDumpModal, ToolsModal } from "./features/tools";
import { ArtifactReviewModal } from "./features/artifacts";
import { AuditLogModal } from "./features/audit";
import { BigToolsModal } from "./features/bigfile";
import { AboutModal } from "./features/about";
import { BigFile, errMessage, Shell } from "./api/services";
import { handleNativeCloseRequest } from "./app/nativeClose";
import { isRecoverableWatchError, watchRecovery } from "./lib/workspace/watchRecovery";

// Preserve dirty-state report ordering even if the bridge executes service
// calls concurrently. A late "dirty" report must not overwrite a newer clean
// state (or vice versa) in the native close gate.
let unsavedResourceReport = Promise.resolve();

export default function App() {
  const booted = useStore((s) => s.appReady);
  const theme = useResolvedTheme();
  useWorkspaceTrust();
  const init = useStore((s) => s.init);
  const enableDraftRecovery = useStore((s) => s.enableDraftRecovery);
  const isOpen = useStore((s) => s.isOpen);
  const workspaceInstanceId = useStore((s) => s.workspaceInstanceId);
  const pickAndOpen = useStore((s) => s.pickAndOpen);
  const toggleSidebar = useStore((s) => s.toggleSidebar);
  const togglePanel = useStore((s) => s.togglePanel);
  const openPalette = useStore((s) => s.openPalette);
  const appendDelta = useStore((s) => s.appendDelta);
  const finishStream = useStore((s) => s.finishStream);
  const failStream = useStore((s) => s.failStream);
  const handleAgentEvent = useStore((s) => s.handleAgentEvent);
  const reloadIfChanged = useStore((s) => s.reloadIfChanged);
  const recoverWatches = useStore((s) => s.recoverWatches);
  const setStatus = useStore((s) => s.setStatus);
  const applyBigFileJobEvent = useStore((s) => s.applyBigFileJobEvent);
  const activePath = useStore((s) => s.activePath);
  const requestCloseTab = useStore((s) => s.requestCloseTab);
  const hasUnsavedResources = useStore((s) =>
    s.draftRecoveryPending.length > 0 || s.draftRecoveryWorking || s.saveCopyBusy ||
    s.workspaceTransitioning || needsCloseReview(s),
  );
  const quitReviewOpen = useStore((s) => s.quitReviewOpen);

  useLayoutEffect(() => {
    document.documentElement.dataset.theme = theme;
    const rgb = theme === "dark" ? [12, 16, 22] as const : [243, 245, 248] as const;
    // Window background is cosmetic. A missing native window in a browser
    // preview must never prevent the renderer from changing palette.
    void Window.SetBackgroundColour(rgb[0], rgb[1], rgb[2], 255).catch(() => {});
    void Events.Emit("app:frame-theme", theme).catch(() => {});
  }, [theme]);

  useEffect(() => {
    const preventNavigation = (event: DragEvent) => event.preventDefault();
    window.addEventListener("dragover", preventNavigation);
    window.addEventListener("drop", preventNavigation);
    enableDraftRecovery();
    void init();
    return () => {
      window.removeEventListener("dragover", preventNavigation);
      window.removeEventListener("drop", preventNavigation);
    };
  }, [enableDraftRecovery, init]);

  useEffect(() => {
    unsavedResourceReport = unsavedResourceReport
      .then(() => Shell.SetUnsavedResources(hasUnsavedResources))
      .catch((error: unknown) => {
        setStatus(`Could not update the native close guard: ${errMessage(error)}`, "error");
      });
  }, [hasUnsavedResources, setStatus]);

  useEffect(() => {
    if (!hasUnsavedResources) return;
    const protectUnsavedResources = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", protectUnsavedResources);
    return () => window.removeEventListener("beforeunload", protectUnsavedResources);
  }, [hasUnsavedResources]);

  useEffect(() => {
    // A replacement workspace is a new recovery domain. Do not carry a failed
    // watcher's retry latch across roots.
    watchRecovery.reset();
  }, [workspaceInstanceId]);

  // Route streamed LLM tokens from Go events into the chat store.
  useEffect(() => {
    // Event payloads cross the Go↔JS bridge as `unknown`; validate field types at
    // runtime before use rather than blindly casting (a malformed/empty payload
    // would otherwise feed `undefined` into the store).
    const rejectChatEvent = (message: string) => {
      setStatus(message, "error");
      useStore.getState().cancelChat();
    };
    const offDelta = Events.On("llm:delta", (e: { data: unknown }) => {
      const payload = parseLLMEvent(e.data);
      if (payload && payload.delta !== undefined) appendDelta(payload.id, payload.delta, payload.seq);
      else rejectChatEvent("Stopped the assistant after receiving a malformed stream event.");
    });
    const offDone = Events.On("llm:done", (e: { data: unknown }) => {
      const payload = parseLLMEvent(e.data);
      if (payload) finishStream(payload.id, payload.seq);
      else rejectChatEvent("Stopped the assistant after receiving a malformed completion event.");
    });
    const offErr = Events.On("llm:error", (e: { data: unknown }) => {
      const payload = parseLLMEvent(e.data);
      if (payload && payload.message !== undefined) failStream(payload.id, payload.message || "Assistant error", payload.seq);
      else rejectChatEvent("Stopped the assistant after receiving a malformed error event.");
    });
    const offAgent = Events.On("agent:event", (e: { data: unknown }) => {
      const payload = parseAgentEvent(e.data);
      if (payload) {
        handleAgentEvent(payload);
      } else {
        rejectChatEvent("Stopped the agent after receiving a malformed event.");
      }
    });
    const offFs = Events.On("fs:changed", (e: { data: unknown }) => {
      const changed = parseChangedFile(e.data);
      if (changed) void reloadIfChanged(changed.path, changed.removed);
      else setStatus("Ignored a malformed filesystem change event.", "error");
    });
    const offRewatch = Events.On("fs:rewatch", () => {
      void recoverWatches();
    });
    const offFsError = Events.On("fs:watch-error", (e: { data: unknown }) => {
      const message = parseErrorMessage(e.data);
      if (message) {
        setStatus(message, "error");
        // Runtime watcher failures retire the backend generation. One live
        // synchronization asks it to rebuild; the coordinator coalesces an
        // error burst and blocks a failed Watch -> error -> Watch loop.
        if (isRecoverableWatchError(message)) {
          watchRecovery.request(async () => {
            const recovered = await recoverWatches();
            if (recovered) setStatus("File watcher recovered and open files are being monitored again.", "success");
            return recovered;
          });
        }
      } else {
        setStatus("The filesystem watcher reported a malformed error event.", "error");
      }
    });
    const offJobs = Events.On("jobs:changed", () => {
      void useStore.getState().loadJobs();
    });
    const offArtifacts = Events.On("artifacts:changed", () => {
      void useStore.getState().loadArtifacts();
    });
    const rejectBigFileJobEvent = () => setStatus("Ignored a malformed big-file job event.", "error");
    const offBigFileJobStart = Events.On("bigfile:job-start", (e: { data: unknown }) => {
      const payload = parseBigFileJobStart(e.data);
      if (payload) applyBigFileJobEvent("start", payload);
      else rejectBigFileJobEvent();
    });
    const offBigFileJobProgress = Events.On("bigfile:job-progress", (e: { data: unknown }) => {
      const payload = parseBigFileJobProgress(e.data);
      if (payload) applyBigFileJobEvent("progress", payload);
      else rejectBigFileJobEvent();
    });
    const offBigFileJobEnd = Events.On("bigfile:job-end", (e: { data: unknown }) => {
      const payload = parseBigFileJobEnd(e.data);
      if (payload) applyBigFileJobEvent("end", payload);
      else rejectBigFileJobEvent();
    });
    // Subscribe first so a job that completes while the snapshot is in flight
    // cannot leave this renderer permanently busy.
    let listening = true;
    void BigFile.GetJobSnapshot().then(({ sequence, active }) => {
      if (!listening) return;
      if (!active) {
        applyBigFileJobEvent("idle", { sequence });
        return;
      }
      const payload = parseBigFileJobStart(active);
      if (payload && payload.sequence === sequence) applyBigFileJobEvent("start", payload);
      else rejectBigFileJobEvent();
    }).catch((error: unknown) => {
      if (listening) setStatus("Could not recover Data Tools progress. " + errMessage(error), "error");
    });
    const offMenu = Events.On("menu", (e: { data: unknown }) => {
      const action = parseMenuAction(e.data);
      if (action) runMenuAction(action);
      else setStatus("Ignored an unknown application menu action.", "error");
    });
    const offCloseRequested = Events.On("app:close-requested", (e: { data: unknown }) => {
      void handleNativeCloseRequest(e.data, {
        // Read directly at request time. The selected React value and the
        // SetUnsavedResources bridge queue can both lag an immediate edit.
        hasUnsavedResources: () => blockNativeClose(useStore.getState()),
        emitDecision: (decision) => Events.Emit("app:close-decision", decision),
        setStatus,
      });
    });
    const offCloseBlocked = Events.On("app:close-blocked", reviewUnsavedChanges);
    return () => {
      listening = false;
      offDelta();
      offDone();
      offErr();
      offAgent();
      offFs();
      offFsError();
      offRewatch();
      offJobs();
      offArtifacts();
      offBigFileJobStart();
      offBigFileJobProgress();
      offBigFileJobEnd();
      offMenu();
      offCloseRequested();
      offCloseBlocked();
    };
  }, [appendDelta, applyBigFileJobEvent, finishStream, failStream, handleAgentEvent, reloadIfChanged, setStatus, recoverWatches]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!booted || e.defaultPrevented || e.isComposing || e.altKey || e.getModifierState("AltGraph")) return;
      const mod = e.ctrlKey || e.metaKey;
      const key = keyboardShortcutKey(e);
      if (mod && document.querySelector('[aria-modal="true"]')) {
        if (["s", "o", "w", "p", "b", "`"].includes(key)) e.preventDefault();
        return;
      }
      // Don't hijack toggle/palette shortcuts while typing in a plain input or
      // textarea (chat box, search, rename modal). The Monaco editor is exempt
      // so quick-open still works from the editor.
      const el = document.activeElement as HTMLElement | null;
      const inPlainField =
        !!el &&
        (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable) &&
        !el.closest(".monaco-editor, .xterm");
      if (mod && key === "s") {
        if (e.shiftKey) {
          e.preventDefault();
          if (isOpen) runMenuAction("save_as");
          return;
        }
        // Monaco registers its own Ctrl+S (format-on-save then write). Let it
        // handle the keystroke when the editor is focused so we don't save
        // twice (and bypass format-on-save) from this global handler.
        if (el && el.closest(".monaco-editor")) return;
        e.preventDefault();
        runMenuAction("save");
        return;
      }
      if (mod && key === "o") {
        e.preventDefault();
        void pickAndOpen();
        return;
      }
      if (mod && key === "w" && activePath) {
        e.preventDefault();
        requestCloseTab(activePath);
        return;
      }
      if (mod && key === "b" && isOpen) {
        e.preventDefault();
        if (e.shiftKey) useStore.getState().toggleAssistant();
        else toggleSidebar();
        return;
      }
      if (inPlainField) return;
      if (mod && e.shiftKey && key === "p") {
        e.preventDefault();
        openPalette("commands");
      } else if (mod && key === "p") {
        e.preventDefault();
        openPalette("files");
      } else if (isOpen && mod && key === "`") {
        e.preventDefault();
        togglePanel();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [activePath, booted, isOpen, pickAndOpen, requestCloseTab, toggleSidebar, togglePanel, openPalette]);

  if (!booted) return <BootSplash />;

  const workbench = (
    <div className="app">
      <RetainedEdits />
      {isOpen ? (
        <Workbench />
      ) : (
        <>
          <div className="welcome-host"><Welcome /></div>
          <StatusBar />
        </>
      )}
      <FileContextMenu />
      <FileOpModal />
      <ConfirmDeleteModal />
      <CloseTabModal />
      <SaveCopyModal />
      <ClearChatModal />
      <FolderReview />
      <CommandPalette />
      <ToolsModal />
      <ArtifactReviewModal />
      <AuditLogModal />
      <CleanDumpModal />
      <BigToolsModal />
      <AboutModal />
      <SettingsModal />
    </div>
  );

  return (
    <>
      <RecoveryBoundary label="workbench" resetKey={workspaceInstanceId}>
        {workbench}
      </RecoveryBoundary>
      <DraftRecoveryModal />
      {quitReviewOpen && <QuitReviewModal />}
    </>
  );
}
