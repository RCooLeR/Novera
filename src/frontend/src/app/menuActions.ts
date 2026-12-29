import { Application } from "@wailsio/runtime";
import { useStore } from "../state/store";
import { needsCloseReview } from "../state/sessionReview";
import { errMessage, Shell } from "../api/services";
import { formatActiveDocument } from "../features/editor";
import { runEditorCommand } from "../features/editor/editorBridge";

const REPO_URL = "https://github.com/RCooLeR/Novera";

export const APP_MENU_ACTIONS = [
  "open_folder",
  "close_folder",
  "new_file",
  "new_folder",
  "save",
  "save_all",
  "save_as",
  "save_copy",
  "quit",
  "edit_undo",
  "edit_redo",
  "edit_cut",
  "edit_copy",
  "edit_paste",
  "edit_select_all",
  "format_document",
  "palette",
  "quickopen",
  "view_tasks",
  "view_explorer",
  "view_search",
  "view_git",
  "view_db",
  "view_artifacts",
  "view_settings",
  "view_problems",
  "toggle_sidebar",
  "toggle_panel",
  "toggle_assistant",
  "layout_conversation",
  "layout_workspace",
  "layout_workspace_only",
  "layout_reset",
  "tool_csv_schema",
  "tool_csv_to_sql",
  "tool_dump_analyze",
  "tool_clean_dump",
  "tool_data_tools",
  "tool_save_artifact",
  "help_about",
  "help_docs",
  "help_issues",
] as const;

export type AppMenuAction = (typeof APP_MENU_ACTIONS)[number];

const editorActionForCommand: Record<string, string> = {
  undo: "undo",
  redo: "redo",
  cut: "editor.action.clipboardCutAction",
  copy: "editor.action.clipboardCopyAction",
  paste: "editor.action.clipboardPasteAction",
  selectAll: "editor.action.selectAll",
};

function browserEdit(command: string) {
  try {
    document.execCommand(command);
  } catch {
    /* Some commands, especially paste, can be blocked by the host browser. */
  }
}

export function isEditTarget(target: Element | null): target is HTMLElement {
  if (!(target instanceof HTMLElement) || !target.isConnected) return false;
  if (target.isContentEditable || target.closest(".monaco-editor")) return true;
  if (target instanceof HTMLTextAreaElement) return !target.disabled;
  return target instanceof HTMLInputElement && !target.disabled &&
    ["text", "password", "search", "email", "url", "tel", "number"].includes(target.type);
}

function edit(command: string, target: Element | null) {
  if (!isEditTarget(target)) return;
  target.focus();
  const editorAction = editorActionForCommand[command];
  if (!editorAction || !target.closest(".monaco-editor")) {
    browserEdit(command);
    return;
  }
  if (!runEditorCommand(editorAction, target)) browserEdit(command);
}

export function reviewUnsavedChanges() {
  const state = useStore.getState();
  if (state.quitReviewOpen || !needsCloseReview(state)) return;
  // Don't stack focus traps or interrupt a save/discard already in progress.
  if (document.querySelector('[aria-modal="true"]')) {
    state.setStatus("Finish the open dialog before reviewing unsaved changes.", "error");
    return;
  }
  state.openQuitReview();
}

export function runMenuAction(action: AppMenuAction, editTarget: Element | null = document.activeElement) {
  const g = useStore.getState();
  if (g.quitReviewOpen) return;
  const showView = g.setView;

  switch (action) {
    case "open_folder":
      void g.pickAndOpen();
      break;
    case "close_folder":
      if (g.isOpen && !g.workspaceTransitioning) void g.requestFolderChange(null);
      break;
    case "new_file":
      if (g.isOpen && !g.workspaceTransitioning) g.startNewFile("");
      break;
    case "new_folder":
      if (g.isOpen && !g.workspaceTransitioning) g.startNewFolder("");
      break;
    case "save":
      void g.saveActive();
      break;
    case "save_all":
      void g.saveAll();
      break;
    case "save_as":
      g.requestSaveCopy("as");
      break;
    case "save_copy":
      g.requestSaveCopy("copy");
      break;
    case "quit":
      if (needsCloseReview(g)) reviewUnsavedChanges();
      else void Application.Quit();
      break;
    case "edit_undo":
      edit("undo", editTarget);
      break;
    case "edit_redo":
      edit("redo", editTarget);
      break;
    case "edit_cut":
      edit("cut", editTarget);
      break;
    case "edit_copy":
      edit("copy", editTarget);
      break;
    case "edit_paste":
      edit("paste", editTarget);
      break;
    case "edit_select_all":
      edit("selectAll", editTarget);
      break;
    case "format_document":
      void formatActiveDocument().then((formatted) => {
        if (!formatted) g.setStatus("No document formatter is available for the active file.", "info");
      }).catch((error: unknown) => g.setStatus(String(error), "error"));
      break;
    case "palette":
      g.openPalette("commands");
      break;
    case "quickopen":
      g.openPalette("files");
      break;
    case "view_tasks":
      showView("tasks");
      break;
    case "view_explorer":
      showView("explorer");
      break;
    case "view_search":
      showView("search");
      break;
    case "view_git":
      showView("git");
      break;
    case "view_db":
      showView("db");
      break;
    case "view_artifacts":
      showView("artifacts");
      break;
    case "view_settings":
      g.openSettings();
      break;
    case "view_problems":
      g.showProblems();
      break;
    case "tool_csv_schema":
      void g.runCsvSchema();
      break;
    case "tool_csv_to_sql":
      void g.runCsvToSql();
      break;
    case "tool_dump_analyze":
      void g.runDumpAnalyze();
      break;
    case "tool_clean_dump":
      g.openCleanDump();
      break;
    case "tool_data_tools":
      g.openDataTools();
      break;
    case "tool_save_artifact":
      g.saveActiveAsArtifact("file");
      break;
    case "help_about":
      g.openAbout();
      break;
    case "help_docs":
      void Shell.OpenExternal(`${REPO_URL}#readme`).catch((error: unknown) => {
        g.setStatus(`Could not open documentation. ${errMessage(error)}`, "error");
      });
      break;
    case "help_issues":
      void Shell.OpenExternal(`${REPO_URL}/issues`).catch((error: unknown) => {
        g.setStatus(`Could not open issue reporting. ${errMessage(error)}`, "error");
      });
      break;
    case "toggle_sidebar":
      g.toggleSidebar();
      break;
    case "toggle_panel":
      g.togglePanel();
      break;
    case "toggle_assistant":
      g.toggleAssistant();
      break;
    case "layout_conversation":
      g.setLayoutPreset("conversation");
      break;
    case "layout_workspace":
      g.setLayoutPreset("workspace");
      break;
    case "layout_workspace_only":
      g.showWorkspaceOnly();
      break;
    case "layout_reset":
      g.resetLayout();
      break;
  }
}
