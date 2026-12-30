import type { OnMount } from "@monaco-editor/react";
import { useStore } from "../../state/store";
import { monaco } from "./monaco";

// Keep only resource identity in Monaco's command registry, never tab text.
export function installEditorSaveAction(editor: Parameters<OnMount>[0], workspaceInstanceId: number, tabInstanceId: number, path: string) {
  return editor.addAction({
    id: "novera.save",
    label: "Save file",
    keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS],
    run: () => {
      const state = useStore.getState();
      if (state.workspaceInstanceId !== workspaceInstanceId || state.workspaceTransitioning || state.activePath !== path) return;
      const tab = state.tabs.find((item) => item.instanceId === tabInstanceId && item.path === path);
      if (!tab || tab.kind !== "file" || tab.binary || tab.tooLarge || tab.forceLargeFileViewer) return;
      if (tab.recovery) state.requestSaveCopy("as", path);
      else void state.saveTab(path);
    },
  });
}
