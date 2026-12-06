import { create } from "zustand";
import type { State } from "./storeTypes";
import { createWorkspaceSlice } from "./slices/workspaceSlice";
import { createEditorSlice } from "./slices/editorSlice";
import { createSaveSlice } from "./slices/saveSlice";
import { createToolsSlice } from "./slices/toolsSlice";
import { createGitSlice } from "./slices/gitSlice";
import { createAssistantSlice } from "./slices/assistantSlice";
import { createSettingsSlice } from "./slices/settingsSlice";
import { createDbSlice } from "./slices/dbSlice";
import { createFileOpsSlice } from "./slices/fileOpsSlice";
import { createSearchSlice } from "./slices/searchSlice";
import { createUiSlice } from "./slices/uiSlice";

export type {
  ToolResult,
  ViewId,
  StatusKind,
  TabKind,
  TabSaveResult,
  ChatMsg,
  PlanStatus,
  PlanStep,
  AgentEvent,
  LLMConfig,
  AgentConfig,
  LLMCredentialState,
  FileMenu,
  PendingFileOp,
  PendingDelete,
  Tab,
  Status,
} from "./storeTypes";
export { DEFAULT_OLLAMA_MODELS, DEFAULT_AGENT_CONFIG, agentConfigFromSettings } from "./settingsState";
export { isUnsavedResourceTab } from "./reconcile";

// One store, composed from concern slices under ./slices. Each slice owns its
// state keys and actions; cross-slice calls go through get().
export const useStore = create<State>()((...args) => ({
  ...createWorkspaceSlice(...args),
  ...createEditorSlice(...args),
  ...createSaveSlice(...args),
  ...createToolsSlice(...args),
  ...createGitSlice(...args),
  ...createAssistantSlice(...args),
  ...createSettingsSlice(...args),
  ...createDbSlice(...args),
  ...createFileOpsSlice(...args),
  ...createSearchSlice(...args),
  ...createUiSlice(...args),
}));
