import { create } from "zustand";
import type { State } from "./storeTypes";
import { createTreeSlice } from "./slices/treeSlice";
import { createWorkspaceSlice } from "./slices/workspaceSlice";
import { createEditorSlice } from "./slices/editorSlice";
import { createDraftRecoverySlice } from "./slices/draftRecoverySlice";
import { createSaveSlice } from "./slices/saveSlice";
import { createToolsSlice } from "./slices/toolsSlice";
import { createGitSlice } from "./slices/gitSlice";
import { createTaskSlice } from "./slices/taskSlice";
import { createAssistantSlice } from "./slices/assistantSlice";
import { createAgentSlice } from "./slices/agentSlice";
import { createStreamSlice } from "./slices/streamSlice";
import { createSettingsSlice } from "./slices/settingsSlice";
import { createDbSlice } from "./slices/dbSlice";
import { createFileOpsSlice } from "./slices/fileOpsSlice";
import { createSearchSlice } from "./slices/searchSlice";
import { createArtifactSlice } from "./slices/artifactSlice";
import { createUiSlice } from "./slices/uiSlice";
import { createLayoutSlice } from "./slices/layoutSlice";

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
export { selectPanelLayout } from "./slices/layoutSlice";

// One store, composed from concern slices under ./slices. Each slice owns its
// state keys and actions; cross-slice calls go through get().
export const useStore = create<State>()((...args) => ({
  ...createWorkspaceSlice(...args),
  ...createTreeSlice(...args),
  ...createEditorSlice(...args),
  ...createDraftRecoverySlice(...args),
  ...createSaveSlice(...args),
  ...createToolsSlice(...args),
  ...createGitSlice(...args),
  ...createAssistantSlice(...args),
  ...createAgentSlice(...args),
  ...createStreamSlice(...args),
  ...createTaskSlice(...args),
  ...createSettingsSlice(...args),
  ...createDbSlice(...args),
  ...createFileOpsSlice(...args),
  ...createSearchSlice(...args),
  ...createArtifactSlice(...args),
  ...createUiSlice(...args),
  ...createLayoutSlice(...args),
}));
